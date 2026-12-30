package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
)

const (
	GameJokePenAddSmall  = "pen_add_small"
	GameJokePenAddBig    = "pen_add_big"
	GameJokePenDiffSmall = "pen_diff_small"
	GameJokePenDiffBig   = "pen_diff_big"
	GameJokePenZero      = "pen_zero"
	GameJokePenReset     = "pen_reset"
	GameJokePenSwap      = "pen_swap"
	GameJokeGiga         = "giga"
	GameJokeUnh          = "unh"
)

// GameJokeCategories lists all supported pre-generated joke categories in stable order.
var GameJokeCategories = []string{
	GameJokePenAddSmall,
	GameJokePenAddBig,
	GameJokePenDiffSmall,
	GameJokePenDiffBig,
	GameJokePenZero,
	GameJokePenReset,
	GameJokePenSwap,
	GameJokeGiga,
	GameJokeUnh,
}

// GameJokeCategoryTargets defines the target number of jokes per batch (22 total).
var GameJokeCategoryTargets = map[string]int{
	GameJokePenAddSmall:  3,
	GameJokePenAddBig:    3,
	GameJokePenDiffSmall: 3,
	GameJokePenDiffBig:   3,
	GameJokePenZero:      2,
	GameJokePenReset:     2,
	GameJokePenSwap:      2,
	GameJokeGiga:         2,
	GameJokeUnh:          2,
}

// GameJokePlayer holds reliable per-player game data for personal joke generation.
type GameJokePlayer struct {
	UserID      int64
	DisplayName string
	PenSize     int
	GigaCount   int
	UnhCount    int
}

// IsValidGameJokeCategory reports whether category is one of the 9 supported game joke categories.
func IsValidGameJokeCategory(category string) bool {
	_, ok := GameJokeCategoryTargets[category]
	return ok
}

// LoadActiveGameJokePlayers returns active players in the target chat with reliable stats from SQLite,
// ordered fairly by oldest last_attempt_day (never-attempted first), then oldest updated_at, then user ID.
func LoadActiveGameJokePlayers(db *sql.DB, chatID int64) ([]GameJokePlayer, error) {
	if db == nil {
		return nil, errors.New("db is nil")
	}

	rows, err := db.Query(`
		SELECT
			p.tg_pen_id,
			COALESCE(NULLIF(TRIM(cm.first_name), ''), NULLIF(TRIM(p.pen_name), ''), ''),
			COALESCE(p.pen_length, 0),
			COALESCE(p.handsome_count, 0),
			COALESCE(p.unhandsome_count, 0)
		FROM pens p
		LEFT JOIN chat_members cm
			ON cm.chat_id = p.tg_chat_id AND cm.user_id = p.tg_pen_id
		LEFT JOIN game_joke_state s
			ON s.chat_id = p.tg_chat_id AND s.user_id = p.tg_pen_id
		WHERE p.tg_chat_id = ? AND p.is_active = TRUE AND p.tg_pen_id IS NOT NULL AND p.tg_pen_id <> 0
		ORDER BY
			COALESCE(s.last_attempt_day, '') ASC,
			COALESCE(s.updated_at, '') ASC,
			p.tg_pen_id ASC`,
		chatID,
	)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Printf("Error closing active game joke players rows: %v", closeErr)
		}
	}()

	var players []GameJokePlayer
	for rows.Next() {
		var p GameJokePlayer
		if err := rows.Scan(&p.UserID, &p.DisplayName, &p.PenSize, &p.GigaCount, &p.UnhCount); err != nil {
			return nil, err
		}
		p.DisplayName = NormalizeMemoryRole(strings.TrimPrefix(strings.TrimSpace(p.DisplayName), "@"), "игрок")
		players = append(players, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return players, nil
}

// GetGameJokeState returns the last Yekaterinburg calendar day attempted (YYYY-MM-DD)
// and the monotonic forget_version for (chatID, userID).
func GetGameJokeState(db *sql.DB, chatID, userID int64) (lastAttemptDay string, forgetVersion int64, err error) {
	if db == nil {
		return "", 0, errors.New("db is nil")
	}

	err = db.QueryRow(
		"SELECT last_attempt_day, forget_version FROM game_joke_state WHERE chat_id = ? AND user_id = ?",
		chatID, userID,
	).Scan(&lastAttemptDay, &forgetVersion)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, nil
	}
	if err != nil {
		return "", 0, err
	}
	return lastAttemptDay, forgetVersion, nil
}

// MarkGameJokeAttemptDay records that a generation attempt for (chatID, userID)
// already happened on dayKey (YYYY-MM-DD in Asia/Yekaterinburg) so restarts do
// not re-spend the same daily quota on invalid/blocked/discarded attempts.
func MarkGameJokeAttemptDay(db *sql.DB, chatID, userID int64, dayKey string, now time.Time) error {
	if db == nil {
		return errors.New("db is nil")
	}
	if dayKey == "" {
		return nil
	}
	nowStr := now.UTC().Format(SQLiteTimestampLayout)
	_, err := db.Exec(
		`INSERT INTO game_joke_state (chat_id, user_id, last_attempt_day, last_generated_day, forget_version, updated_at)
		VALUES (?, ?, ?, '', 0, ?)
		ON CONFLICT (chat_id, user_id) DO UPDATE SET
			last_attempt_day = excluded.last_attempt_day,
			updated_at = excluded.updated_at`,
		chatID, userID, dayKey, nowStr,
	)
	return err
}

// CountGameJokePlayerAttemptsForDay returns how many distinct players (user_id > 0)
// in chatID already had a generation attempt on dayKey.
func CountGameJokePlayerAttemptsForDay(db *sql.DB, chatID int64, dayKey string) (int, error) {
	if db == nil {
		return 0, errors.New("db is nil")
	}
	var count int
	err := db.QueryRow(
		"SELECT COUNT(*) FROM game_joke_state WHERE chat_id = ? AND user_id > 0 AND last_attempt_day = ?",
		chatID, dayKey,
	).Scan(&count)
	return count, err
}

// GameJokeState holds the full persisted per-set state for (chatID, userID).
type GameJokeState struct {
	LastAttemptDay     string
	LastGeneratedDay   string
	ForgetVersion      int64
	RetryEligibleDay   string
	RetryAttemptDay    string
	RetryForgetVersion int64
}

// GetGameJokeFullState returns the full persisted state for (chatID, userID).
func GetGameJokeFullState(db *sql.DB, chatID, userID int64) (GameJokeState, error) {
	var st GameJokeState
	st.RetryForgetVersion = -1
	if db == nil {
		return st, errors.New("db is nil")
	}

	err := db.QueryRow(
		`SELECT last_attempt_day, last_generated_day, forget_version,
			retry_eligible_day, retry_attempt_day, retry_forget_version
		FROM game_joke_state WHERE chat_id = ? AND user_id = ?`,
		chatID, userID,
	).Scan(
		&st.LastAttemptDay,
		&st.LastGeneratedDay,
		&st.ForgetVersion,
		&st.RetryEligibleDay,
		&st.RetryAttemptDay,
		&st.RetryForgetVersion,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	return st, nil
}

// MarkGameJokeRetryEligible records that today's main-pass attempt for (chatID, userID)
// failed with a retryable error (timeout, 5xx, invalid JSON, empty/save error).
// For personal sets (userID != 0), it verifies forget_version has not changed since
// expectedForgetVersion so a concurrent /forgetme is never bypassed.
func MarkGameJokeRetryEligible(db *sql.DB, chatID, userID int64, dayKey string, expectedForgetVersion int64, now time.Time) error {
	if db == nil {
		return errors.New("db is nil")
	}
	if dayKey == "" {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if userID != 0 {
		var currentVersion int64
		err := tx.QueryRow(
			"SELECT forget_version FROM game_joke_state WHERE chat_id = ? AND user_id = ?",
			chatID, userID,
		).Scan(&currentVersion)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if currentVersion != expectedForgetVersion {
			return nil
		}
	}

	nowStr := now.UTC().Format(SQLiteTimestampLayout)
	if _, err := tx.Exec(
		`INSERT INTO game_joke_state (
			chat_id, user_id, last_attempt_day, last_generated_day,
			forget_version, retry_eligible_day, retry_forget_version, updated_at
		) VALUES (?, ?, ?, '', 0, ?, ?, ?)
		ON CONFLICT (chat_id, user_id) DO UPDATE SET
			retry_eligible_day = excluded.retry_eligible_day,
			retry_forget_version = excluded.retry_forget_version,
			updated_at = excluded.updated_at`,
		chatID, userID, dayKey, dayKey, expectedForgetVersion, nowStr,
	); err != nil {
		return err
	}
	return tx.Commit()
}

// ClaimGameJokeRetryAttempt atomically records that the single catch-up retry
// attempt for (chatID, userID) on dayKey has begun before calling the API, only
// if the set is still eligible right now (attempted today, not generated today,
// retry-eligible today, not yet retried today, and for personal sets forget_version
// still matches both expectedForgetVersion and retry_forget_version).
func ClaimGameJokeRetryAttempt(db *sql.DB, chatID, userID int64, dayKey string, expectedForgetVersion int64, now time.Time) (bool, error) {
	if db == nil {
		return false, errors.New("db is nil")
	}
	if dayKey == "" {
		return false, nil
	}
	nowStr := now.UTC().Format(SQLiteTimestampLayout)
	var (
		res sql.Result
		err error
	)
	if userID == 0 {
		res, err = db.Exec(
			`UPDATE game_joke_state
			SET retry_attempt_day = ?, updated_at = ?
			WHERE chat_id = ? AND user_id = 0
				AND last_attempt_day = ?
				AND last_generated_day <> ?
				AND retry_eligible_day = ?
				AND retry_attempt_day <> ?`,
			dayKey, nowStr, chatID, dayKey, dayKey, dayKey, dayKey,
		)
	} else {
		res, err = db.Exec(
			`UPDATE game_joke_state
			SET retry_attempt_day = ?, updated_at = ?
			WHERE chat_id = ? AND user_id = ?
				AND last_attempt_day = ?
				AND last_generated_day <> ?
				AND retry_eligible_day = ?
				AND retry_attempt_day <> ?
				AND forget_version = ?
				AND retry_forget_version = ?`,
			dayKey, nowStr, chatID, userID, dayKey, dayKey, dayKey, dayKey, expectedForgetVersion, expectedForgetVersion,
		)
	}
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected == 1, nil
}

// HasRetryableGameJokeSetsForDay reports whether the shared set or any player set
// in chatID has a retryable failure for dayKey that has not yet been retried and
// was not invalidated by /forgetme.
func HasRetryableGameJokeSetsForDay(db *sql.DB, chatID int64, dayKey string) (bool, error) {
	if db == nil {
		return false, errors.New("db is nil")
	}
	var exists int
	err := db.QueryRow(
		`SELECT EXISTS(
			SELECT 1 FROM game_joke_state
			WHERE chat_id = ? AND user_id >= 0
				AND last_attempt_day = ?
				AND last_generated_day <> ?
				AND retry_eligible_day = ?
				AND retry_attempt_day <> ?
				AND (user_id = 0 OR forget_version = retry_forget_version)
		)`,
		chatID, dayKey, dayKey, dayKey, dayKey,
	).Scan(&exists)
	if err != nil {
		return false, err
	}
	return exists != 0, nil
}

const gameJokeQuotaStateUserID int64 = -1

// GameJokeRetryPassState holds the persisted single catch-up pass record
// for (chatID, dayKey) from game_joke_retry_passes.
type GameJokeRetryPassState struct {
	RetryAt     time.Time
	StartedAt   time.Time
	CompletedAt time.Time
}

// GetGameJokeRetryPassState returns the persisted single catch-up pass record
// for (chatID, dayKey) from game_joke_retry_passes.
func GetGameJokeRetryPassState(db *sql.DB, chatID int64, dayKey string) (GameJokeRetryPassState, bool, error) {
	var st GameJokeRetryPassState
	if db == nil {
		return st, false, errors.New("db is nil")
	}
	var rawRetryAt, rawStartedAt, rawCompletedAt string
	err := db.QueryRow(
		"SELECT retry_at, started_at, completed_at FROM game_joke_retry_passes WHERE chat_id = ? AND day_key = ?",
		chatID, dayKey,
	).Scan(&rawRetryAt, &rawStartedAt, &rawCompletedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return st, false, nil
	}
	if err != nil {
		return st, false, err
	}
	if strings.TrimSpace(rawRetryAt) != "" {
		parsed, parseErr := time.Parse(SQLiteTimestampLayout, rawRetryAt)
		if parseErr != nil {
			return st, true, parseErr
		}
		st.RetryAt = parsed
	}
	if strings.TrimSpace(rawStartedAt) != "" {
		parsed, parseErr := time.Parse(SQLiteTimestampLayout, rawStartedAt)
		if parseErr != nil {
			return st, true, parseErr
		}
		st.StartedAt = parsed
	}
	if strings.TrimSpace(rawCompletedAt) != "" {
		parsed, parseErr := time.Parse(SQLiteTimestampLayout, rawCompletedAt)
		if parseErr != nil {
			return st, true, parseErr
		}
		st.CompletedAt = parsed
	}
	return st, true, nil
}

// ScheduleGameJokeRetryPass inserts the single catch-up pass schedule for (chatID, dayKey)
// if it does not already exist. Existing schedules are never shifted forward.
func ScheduleGameJokeRetryPass(db *sql.DB, chatID int64, dayKey string, retryAt time.Time) (effectiveRetryAt time.Time, scheduled bool, err error) {
	if db == nil {
		return time.Time{}, false, errors.New("db is nil")
	}
	tx, err := db.Begin()
	if err != nil {
		return time.Time{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	var rawRetryAt, rawStartedAt, rawCompletedAt string
	err = tx.QueryRow(
		"SELECT retry_at, started_at, completed_at FROM game_joke_retry_passes WHERE chat_id = ? AND day_key = ?",
		chatID, dayKey,
	).Scan(&rawRetryAt, &rawStartedAt, &rawCompletedAt)
	if err == nil {
		if strings.TrimSpace(rawStartedAt) != "" || strings.TrimSpace(rawCompletedAt) != "" {
			return time.Time{}, false, nil
		}
		if strings.TrimSpace(rawRetryAt) != "" {
			parsed, parseErr := time.Parse(SQLiteTimestampLayout, rawRetryAt)
			if parseErr != nil {
				return time.Time{}, false, parseErr
			}
			return parsed, false, nil
		}
		return time.Time{}, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, err
	}

	retryStr := retryAt.UTC().Format(SQLiteTimestampLayout)
	if _, err := tx.Exec(
		`INSERT INTO game_joke_retry_passes (chat_id, day_key, retry_at, started_at, completed_at)
		VALUES (?, ?, ?, '', '')`,
		chatID, dayKey, retryStr,
	); err != nil {
		return time.Time{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return time.Time{}, false, err
	}
	return retryAt, true, nil
}

// ClaimGameJokeRetryPass atomically records started_at for (chatID, dayKey) once
// retry_at has been reached, before any API request is issued.
func ClaimGameJokeRetryPass(db *sql.DB, chatID int64, dayKey string, now time.Time) (bool, error) {
	if db == nil {
		return false, errors.New("db is nil")
	}
	tx, err := db.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	var rawRetryAt, rawStartedAt, rawCompletedAt string
	err = tx.QueryRow(
		"SELECT retry_at, started_at, completed_at FROM game_joke_retry_passes WHERE chat_id = ? AND day_key = ?",
		chatID, dayKey,
	).Scan(&rawRetryAt, &rawStartedAt, &rawCompletedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(rawStartedAt) != "" || strings.TrimSpace(rawCompletedAt) != "" || strings.TrimSpace(rawRetryAt) == "" {
		return false, nil
	}
	retryAt, err := time.Parse(SQLiteTimestampLayout, rawRetryAt)
	if err != nil {
		return false, err
	}
	if now.Before(retryAt) {
		return false, nil
	}

	nowStr := now.UTC().Format(SQLiteTimestampLayout)
	res, err := tx.Exec(
		`UPDATE game_joke_retry_passes
		SET started_at = ?
		WHERE chat_id = ? AND day_key = ? AND started_at = '' AND completed_at = ''`,
		nowStr, chatID, dayKey,
	)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if affected != 1 {
		return false, nil
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// CompleteGameJokeRetryPass marks a claimed catch-up pass for (chatID, dayKey)
// as finished so later passes on the same day do not resume it.
func CompleteGameJokeRetryPass(db *sql.DB, chatID int64, dayKey string, now time.Time) error {
	if db == nil {
		return errors.New("db is nil")
	}
	nowStr := now.UTC().Format(SQLiteTimestampLayout)
	_, err := db.Exec(
		`UPDATE game_joke_retry_passes
		SET completed_at = ?
		WHERE chat_id = ? AND day_key = ? AND started_at <> '' AND completed_at = ''`,
		nowStr, chatID, dayKey,
	)
	return err
}

// GetGameJokeQuotaBlockedUntil returns the persisted timestamp until which
// background game-joke generation for chatID is paused after a 429 response.
func GetGameJokeQuotaBlockedUntil(db *sql.DB, chatID int64) (time.Time, error) {
	if db == nil {
		return time.Time{}, errors.New("db is nil")
	}
	var raw string
	err := db.QueryRow(
		"SELECT blocked_until FROM game_joke_state WHERE chat_id = ? AND user_id = ?",
		chatID, gameJokeQuotaStateUserID,
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || strings.TrimSpace(raw) == "" {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	parsed, err := time.Parse(SQLiteTimestampLayout, raw)
	if err != nil {
		return time.Time{}, err
	}
	return parsed, nil
}

// SetGameJokeQuotaBlockedUntil persists a quota/rate-limit cooldown boundary for chatID.
func SetGameJokeQuotaBlockedUntil(db *sql.DB, chatID int64, until, now time.Time) error {
	if db == nil {
		return errors.New("db is nil")
	}
	untilStr := ""
	if !until.IsZero() {
		untilStr = until.UTC().Format(SQLiteTimestampLayout)
	}
	nowStr := now.UTC().Format(SQLiteTimestampLayout)
	_, err := db.Exec(
		`INSERT INTO game_joke_state (chat_id, user_id, last_attempt_day, last_generated_day, forget_version, blocked_until, temp_429_count, updated_at)
		VALUES (?, ?, '', '', 0, ?, 0, ?)
		ON CONFLICT (chat_id, user_id) DO UPDATE SET
			blocked_until = excluded.blocked_until,
			updated_at = excluded.updated_at`,
		chatID, gameJokeQuotaStateUserID, untilStr, nowStr,
	)
	return err
}

// RecordGameJokeTempRateLimit increments the persisted temporary-429 counter for
// (chatID, dayKey) and persists blocked_until. Once the count reaches maxTemp429PerDay
// (e.g., 3 = initial attempt + 2 same-day resumptions), blocked_until is extended to
// dayEnd so restarts on the same Yekaterinburg day cannot bypass the daily resume cap.
// On a new dayKey, the counter resets automatically.
func RecordGameJokeTempRateLimit(
	db *sql.DB,
	chatID int64,
	dayKey string,
	maxTemp429PerDay int,
	until, dayEnd, now time.Time,
) (time.Time, error) {
	if db == nil {
		return until, errors.New("db is nil")
	}

	tx, err := db.Begin()
	if err != nil {
		return until, err
	}
	defer func() { _ = tx.Rollback() }()

	var (
		storedDay string
		count     int
	)
	err = tx.QueryRow(
		"SELECT last_attempt_day, temp_429_count FROM game_joke_state WHERE chat_id = ? AND user_id = ?",
		chatID, gameJokeQuotaStateUserID,
	).Scan(&storedDay, &count)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return until, err
	}
	if storedDay != dayKey {
		count = 0
	}
	count++

	effectiveUntil := until
	if maxTemp429PerDay > 0 && count >= maxTemp429PerDay && !dayEnd.IsZero() {
		effectiveUntil = dayEnd
	}
	if !dayEnd.IsZero() && effectiveUntil.After(dayEnd) {
		effectiveUntil = dayEnd
	}

	untilStr := effectiveUntil.UTC().Format(SQLiteTimestampLayout)
	nowStr := now.UTC().Format(SQLiteTimestampLayout)
	if _, err := tx.Exec(
		`INSERT INTO game_joke_state (chat_id, user_id, last_attempt_day, last_generated_day, forget_version, blocked_until, temp_429_count, updated_at)
		VALUES (?, ?, ?, '', 0, ?, ?, ?)
		ON CONFLICT (chat_id, user_id) DO UPDATE SET
			last_attempt_day = excluded.last_attempt_day,
			blocked_until = excluded.blocked_until,
			temp_429_count = excluded.temp_429_count,
			updated_at = excluded.updated_at`,
		chatID, gameJokeQuotaStateUserID, dayKey, untilStr, count, nowStr,
	); err != nil {
		return until, err
	}
	if err := tx.Commit(); err != nil {
		return until, err
	}
	return effectiveUntil, nil
}

// SaveGameJokeBatch atomically stores a validated batch of jokes for (chatID, userID)
// (userID=0 for the shared chat pool). For personal pools (userID != 0), if /forgetme
// bumped forget_version since expectedForgetVersion was read, the entire batch is
// discarded so forgotten facts cannot be resurrected.
func SaveGameJokeBatch(
	db *sql.DB,
	chatID, userID int64,
	dayKey string,
	expectedForgetVersion int64,
	jokes map[string][]string,
	now, expiresAt time.Time,
) (saved int, discarded bool, err error) {
	if db == nil {
		return 0, false, errors.New("db is nil")
	}

	tx, err := db.Begin()
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = tx.Rollback() }()

	if userID != 0 {
		var currentVersion int64
		err := tx.QueryRow(
			"SELECT forget_version FROM game_joke_state WHERE chat_id = ? AND user_id = ?",
			chatID, userID,
		).Scan(&currentVersion)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return 0, false, err
		}
		if currentVersion != expectedForgetVersion {
			return 0, true, nil
		}
	}

	nowStr := now.UTC().Format(SQLiteTimestampLayout)
	expiresStr := expiresAt.UTC().Format(SQLiteTimestampLayout)

	if _, err := tx.Exec(
		"DELETE FROM game_jokes WHERE chat_id = ? AND user_id = ? AND expires_at <= ?",
		chatID, userID, nowStr,
	); err != nil {
		return 0, false, err
	}

	for _, category := range GameJokeCategories {
		items := jokes[category]
		if len(items) == 0 {
			continue
		}
		for _, text := range items {
			text = strings.TrimSpace(text)
			if text == "" {
				continue
			}
			res, err := tx.Exec(
				`INSERT INTO game_jokes (chat_id, user_id, category, text, created_at, expires_at)
				VALUES (?, ?, ?, ?, ?, ?)
				ON CONFLICT (chat_id, user_id, category, text) DO UPDATE SET
					created_at = excluded.created_at,
					expires_at = excluded.expires_at`,
				chatID, userID, category, text, nowStr, expiresStr,
			)
			if err != nil {
				return 0, false, err
			}
			if affected, err := res.RowsAffected(); err == nil && affected > 0 {
				saved += int(affected)
			}
		}
		if err := pruneGameJokesCategoryTx(tx, chatID, userID, category, GameJokeCategoryTargets[category]); err != nil {
			return 0, false, err
		}
	}

	if saved > 0 && dayKey != "" {
		if _, err := tx.Exec(
			`INSERT INTO game_joke_state (
				chat_id, user_id, last_attempt_day, last_generated_day,
				forget_version, retry_eligible_day, retry_forget_version, updated_at
			) VALUES (?, ?, ?, ?, 0, '', -1, ?)
			ON CONFLICT (chat_id, user_id) DO UPDATE SET
				last_attempt_day = excluded.last_attempt_day,
				last_generated_day = excluded.last_generated_day,
				retry_eligible_day = '',
				retry_forget_version = -1,
				updated_at = excluded.updated_at`,
			chatID, userID, dayKey, dayKey, nowStr,
		); err != nil {
			return 0, false, err
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	return saved, false, nil
}

func pruneGameJokesCategoryTx(tx *sql.Tx, chatID, userID int64, category string, keep int) error {
	if keep <= 0 {
		return nil
	}
	rows, err := tx.Query(
		`SELECT id FROM game_jokes
		WHERE chat_id = ? AND user_id = ? AND category = ?
		ORDER BY created_at DESC, id DESC`,
		chatID, userID, category,
	)
	if err != nil {
		return err
	}
	var toDelete []int64
	seen := 0
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		seen++
		if seen > keep {
			toDelete = append(toDelete, id)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, id := range toDelete {
		if _, err := tx.Exec("DELETE FROM game_jokes WHERE id = ?", id); err != nil {
			return err
		}
	}
	return nil
}

// PopGameJokeForPlayer atomically selects and removes one non-expired joke for
// the given chat and category, preferring a personal joke for userID and falling
// back to the shared chat pool (user_id=0). personal reports whether the returned
// joke came from the player's personal pool (so callers can redact it from
// shared memory and logs).
func PopGameJokeForPlayer(db *sql.DB, chatID, userID int64, category string, now time.Time) (text string, personal bool, ok bool, err error) {
	if db == nil || !IsValidGameJokeCategory(category) {
		return "", false, false, nil
	}

	tx, err := db.Begin()
	if err != nil {
		return "", false, false, err
	}
	defer func() { _ = tx.Rollback() }()

	nowStr := now.UTC().Format(SQLiteTimestampLayout)

	if userID != 0 {
		if picked, found, err := popOneGameJokeTx(tx, chatID, userID, category, nowStr); err != nil {
			return "", false, false, err
		} else if found {
			if err := tx.Commit(); err != nil {
				return "", false, false, err
			}
			return picked, true, true, nil
		}
	}

	if picked, found, err := popOneGameJokeTx(tx, chatID, 0, category, nowStr); err != nil {
		return "", false, false, err
	} else if found {
		if err := tx.Commit(); err != nil {
			return "", false, false, err
		}
		return picked, false, true, nil
	}

	return "", false, false, nil
}

func popOneGameJokeTx(tx *sql.Tx, chatID, userID int64, category, nowStr string) (string, bool, error) {
	var (
		id   int64
		text string
	)
	err := tx.QueryRow(
		`SELECT id, text FROM game_jokes
		WHERE chat_id = ? AND user_id = ? AND category = ? AND expires_at > ?
		ORDER BY RANDOM()
		LIMIT 1`,
		chatID, userID, category, nowStr,
	).Scan(&id, &text)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}

	res, err := tx.Exec("DELETE FROM game_jokes WHERE id = ?", id)
	if err != nil {
		return "", false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return "", false, err
	}
	if affected != 1 {
		return "", false, fmt.Errorf("pop game joke: expected 1 deleted row, got %d", affected)
	}
	return text, true, nil
}

// DeleteExpiredGameJokes removes all expired jokes across all chats and players.
func DeleteExpiredGameJokes(db *sql.DB, now time.Time) (int64, error) {
	if db == nil {
		return 0, errors.New("db is nil")
	}
	res, err := db.Exec(
		"DELETE FROM game_jokes WHERE expires_at <= ?",
		now.UTC().Format(SQLiteTimestampLayout),
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// deletePersonalGameJokesForUser removes all cached personal jokes for one user
// in one chat and increments forget_version so any in-flight generation started
// before /forgetme cannot reinsert jokes derived from forgotten facts.
func deletePersonalGameJokesForUser(exec SQLExecutor, chatID, userID int64, now time.Time) (int64, error) {
	if userID == 0 {
		return 0, nil
	}
	res, err := exec.Exec(
		"DELETE FROM game_jokes WHERE chat_id = ? AND user_id = ?",
		chatID, userID,
	)
	if err != nil {
		return 0, err
	}
	deleted, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}

	nowStr := now.UTC().Format(SQLiteTimestampLayout)
	if _, err := exec.Exec(
		`INSERT INTO game_joke_state (
			chat_id, user_id, last_attempt_day, last_generated_day,
			forget_version, retry_eligible_day, retry_forget_version, updated_at
		) VALUES (?, ?, '', '', 1, '', -1, ?)
		ON CONFLICT (chat_id, user_id) DO UPDATE SET
			forget_version = game_joke_state.forget_version + 1,
			retry_eligible_day = '',
			retry_forget_version = -1,
			updated_at = excluded.updated_at`,
		chatID, userID, nowStr,
	); err != nil {
		return deleted, err
	}
	return deleted, nil
}

// LoadGameJokeTextsForDedup returns the unexpired phrases of the other kind of
// set in the same chat: for the shared set (userID == 0) all personal phrases,
// for a personal set the shared phrases. Callers use it to avoid saving the same
// phrase into the shared and a personal set of one chat on one day.
func LoadGameJokeTextsForDedup(db *sql.DB, chatID, userID int64, now time.Time) ([]string, error) {
	if db == nil {
		return nil, errors.New("db is nil")
	}
	userClause := "user_id = 0"
	if userID == 0 {
		userClause = "user_id <> 0"
	}
	rows, err := db.Query(
		"SELECT text FROM game_jokes WHERE chat_id = ? AND expires_at > ? AND "+userClause,
		chatID, now.UTC().Format(SQLiteTimestampLayout),
	)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Printf("Error closing game joke dedup rows: %v", closeErr)
		}
	}()

	var texts []string
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return nil, err
		}
		texts = append(texts, text)
	}
	return texts, rows.Err()
}

// CountGameJokes returns the number of stored jokes for (chatID, userID).
func CountGameJokes(db *sql.DB, chatID, userID int64) (int, error) {
	if db == nil {
		return 0, errors.New("db is nil")
	}
	var count int
	err := db.QueryRow(
		"SELECT COUNT(*) FROM game_jokes WHERE chat_id = ? AND user_id = ?",
		chatID, userID,
	).Scan(&count)
	return count, err
}

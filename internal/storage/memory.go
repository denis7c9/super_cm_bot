package storage

import (
	"database/sql"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/go-telegram/bot/models"
)

const (
	GeminiMemoryWindow         = 24 * time.Hour
	maxGeminiUserFactsPerOwner = 30
)

// SaveGeminiMemory сохраняет реплику в краткосрочную память. userID — tg id
// автора (0 для самого бота): роль это отображаемое имя, по нему тёзки
// неотличимы, а адресная чистка должна попадать ровно в одного человека.
func SaveGeminiMemory(db *sql.DB, chatID, userID int64, role, content string, createdAt time.Time) error {
	if db == nil {
		return errors.New("db is nil")
	}
	content = strings.TrimSpace(content)
	if content == "" {
		return nil
	}

	_, err := db.Exec(
		"INSERT INTO gemini_memories (chat_id, user_id, role, content, created_at) VALUES (?, ?, ?, ?, ?)",
		chatID, userID, role, content, createdAt.UTC().Format(SQLiteTimestampLayout),
	)
	return err
}

// SaveGeminiBotMessage also records the message ID so reactions can be attributed to the bot.
// A blank content value records ownership only, for replies that bypass memory.
func SaveGeminiBotMessage(db *sql.DB, chatID int64, messageID int, content string, createdAt time.Time) error {
	if messageID <= 0 {
		return SaveGeminiMemory(db, chatID, 0, "bot", content, createdAt)
	}
	_, err := db.Exec(`
		INSERT INTO gemini_memories (chat_id, user_id, role, content, created_at, telegram_message_id)
		VALUES (?, 0, 'bot', ?, ?, ?)
		ON CONFLICT DO NOTHING`,
		chatID, strings.TrimSpace(content), createdAt.UTC().Format(SQLiteTimestampLayout), messageID)
	return err
}

// NormalizeMemoryRole cleans a speaker name for memory storage and prompt display.
func NormalizeMemoryRole(value, fallback string) string {
	replacer := strings.NewReplacer("\r", " ", "\n", " ", ":", " ")
	cleaned := strings.TrimSpace(replacer.Replace(value))
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	if cleaned == "" {
		return fallback
	}
	return cleaned
}

// NormalizeGeminiFactText cleans whitespace in a remembered user fact.
func NormalizeGeminiFactText(value string) string {
	replacer := strings.NewReplacer("\r", " ", "\n", " ")
	cleaned := strings.TrimSpace(replacer.Replace(value))
	return strings.Join(strings.Fields(cleaned), " ")
}

type GeminiUserFact struct {
	UserName string
	Fact     string
}

// SaveGeminiUserFact stores one fact about a chat member. userID is the
// immutable Telegram ID of that member, or 0 when the name Gemini used could
// not be resolved to exactly one member: such facts still feed the shared chat
// context, but they never belong to anybody personally.
func SaveGeminiUserFact(db *sql.DB, chatID, userID int64, userName, fact string, createdAt time.Time) error {
	if db == nil {
		return errors.New("db is nil")
	}
	userName = NormalizeMemoryRole(userName, "")
	fact = NormalizeGeminiFactText(fact)
	if userName == "" || fact == "" {
		return nil
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}

	_, err = tx.Exec(
		`INSERT INTO gemini_user_facts (chat_id, user_id, user_name, fact, created_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (chat_id, user_name, fact) DO UPDATE SET user_id = excluded.user_id
		WHERE gemini_user_facts.user_id = 0 AND excluded.user_id <> 0`,
		chatID, userID, userName, fact, createdAt.UTC().Format(SQLiteTimestampLayout),
	)
	if err != nil {
		_ = tx.Rollback()
		return err
	}

	if err := pruneGeminiUserFacts(tx, chatID, userID, userName, maxGeminiUserFactsPerOwner); err != nil {
		_ = tx.Rollback()
		return err
	}

	return tx.Commit()
}

func pruneGeminiUserFacts(tx *sql.Tx, chatID, userID int64, userName string, limit int) error {
	if limit <= 0 {
		return nil
	}

	ids, err := geminiUserFactIDsToPrune(tx, chatID, userID, userName, limit)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := tx.Exec("DELETE FROM gemini_user_facts WHERE id = ?", id); err != nil {
			return err
		}
	}
	return nil
}

// geminiUserFactIDsToPrune returns the facts of one owner beyond the keep
// newest ones. Owned facts are grouped by Telegram ID, ownerless ones by name.
func geminiUserFactIDsToPrune(tx *sql.Tx, chatID, userID int64, userName string, keep int) ([]int64, error) {
	rows, err := tx.Query(
		`SELECT id, user_name
		FROM gemini_user_facts
		WHERE chat_id = ? AND user_id = ?
		ORDER BY created_at DESC, id DESC`,
		chatID, userID,
	)
	if err != nil {
		return nil, err
	}

	wantedName := NormalizePersonName(userName)
	ids := make([]int64, 0)
	matched := 0
	for rows.Next() {
		var (
			id      int64
			rowName string
		)
		if err := rows.Scan(&id, &rowName); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if userID == 0 && NormalizePersonName(rowName) != wantedName {
			continue
		}
		matched++
		if matched > keep {
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return ids, nil
}

// DeleteGeminiUserFactsForUser deletes the facts owned by one Telegram user in
// one chat and returns the number of deleted rows.
func DeleteGeminiUserFactsForUser(db *sql.DB, chatID, userID int64) (int64, error) {
	if db == nil {
		return 0, errors.New("db is nil")
	}
	if userID == 0 {
		return 0, nil
	}

	result, err := db.Exec(
		"DELETE FROM gemini_user_facts WHERE chat_id = ? AND user_id = ?",
		chatID, userID,
	)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// ChatMember is one person seen in a chat, with the names they can be called by.
type ChatMember struct {
	ID        int64
	FirstName string
	LastName  string
	UserName  string
}

// NameKeys returns the normalized names this member answers to.
func (m ChatMember) NameKeys() []string {
	return PersonNameKeys(m.FirstName, m.LastName, m.UserName)
}

// RememberChatMember refreshes the chat roster from an incoming message, so
// facts told about somebody in the third person can later be matched to a
// telegram ID by name.
func RememberChatMember(db *sql.DB, chatID int64, user *models.User) {
	if db == nil || user == nil || user.ID == 0 || user.IsBot {
		return
	}

	_, err := db.Exec(
		`INSERT INTO chat_members (chat_id, user_id, first_name, last_name, user_name, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (chat_id, user_id) DO UPDATE SET
			first_name = excluded.first_name,
			last_name = excluded.last_name,
			user_name = excluded.user_name,
			updated_at = excluded.updated_at`,
		chatID, user.ID, user.FirstName, user.LastName, user.Username,
		time.Now().UTC().Format(SQLiteTimestampLayout),
	)
	if err != nil {
		log.Printf("RememberChatMember: %v", err)
	}
}

// LoadChatMembers returns everybody known in one chat.
func LoadChatMembers(db *sql.DB, chatID int64) ([]ChatMember, error) {
	if db == nil {
		return nil, errors.New("db is nil")
	}

	rows, err := db.Query(
		"SELECT user_id, first_name, last_name, user_name FROM chat_members WHERE chat_id = ?",
		chatID,
	)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Printf("Error closing chat members rows: %v", closeErr)
		}
	}()

	members := make([]ChatMember, 0)
	for rows.Next() {
		var member ChatMember
		if err := rows.Scan(&member.ID, &member.FirstName, &member.LastName, &member.UserName); err != nil {
			return nil, err
		}
		members = append(members, member)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return members, nil
}

// ResolveGeminiFactUserID maps the name from a [SAVE: Name — fact] tag to an
// immutable Telegram ID.
func ResolveGeminiFactUserID(db *sql.DB, chatID int64, factName string, author *models.User) int64 {
	factKey := NormalizePersonName(factName)
	if factKey == "" {
		return 0
	}

	if author != nil && author.ID != 0 && containsString(PersonNameKeys(author.FirstName, author.LastName, author.Username), factKey) {
		return author.ID
	}

	if db == nil {
		return 0
	}
	members, err := LoadChatMembers(db, chatID)
	if err != nil {
		log.Printf("ResolveGeminiFactUserID: load chat members error: %v", err)
		return 0
	}

	return singleMemberByNameKey(members, factKey, 0)
}

func singleMemberByNameKey(members []ChatMember, nameKey string, selfID int64) int64 {
	var resolved int64
	for _, member := range members {
		if member.ID == 0 || !containsString(member.NameKeys(), nameKey) {
			continue
		}
		if resolved != 0 && resolved != member.ID {
			return 0
		}
		resolved = member.ID
	}
	if selfID != 0 && resolved != 0 && resolved != selfID {
		return 0
	}
	return resolved
}

// ClaimOwnerlessGeminiUserFacts binds the facts saved before owners were
// recorded to the user they are about, and returns how many were claimed.
func ClaimOwnerlessGeminiUserFacts(db *sql.DB, chatID int64, user *models.User) (int64, error) {
	if db == nil {
		return 0, errors.New("db is nil")
	}
	if user == nil || user.ID == 0 {
		return 0, nil
	}

	ownKeys := PersonNameKeys(user.FirstName, user.LastName, user.Username)
	if len(ownKeys) == 0 {
		return 0, nil
	}

	members, err := LoadChatMembers(db, chatID)
	if err != nil {
		return 0, err
	}

	rows, err := db.Query(
		"SELECT DISTINCT user_name FROM gemini_user_facts WHERE chat_id = ? AND user_id = 0",
		chatID,
	)
	if err != nil {
		return 0, err
	}
	ownerless := make([]string, 0)
	for rows.Next() {
		var userName string
		if err := rows.Scan(&userName); err != nil {
			_ = rows.Close()
			return 0, err
		}
		ownerless = append(ownerless, userName)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}

	var claimed int64
	for _, userName := range ownerless {
		nameKey := NormalizePersonName(userName)
		if !containsString(ownKeys, nameKey) {
			continue
		}
		if singleMemberByNameKey(members, nameKey, user.ID) == 0 {
			continue
		}

		result, err := db.Exec(
			"UPDATE gemini_user_facts SET user_id = ? WHERE chat_id = ? AND user_id = 0 AND user_name = ?",
			user.ID, chatID, userName,
		)
		if err != nil {
			return claimed, err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return claimed, err
		}
		claimed += affected
	}
	return claimed, nil
}

func LoadRandomGeminiUserFacts(db *sql.DB, chatID int64, limit int) ([]GeminiUserFact, error) {
	if db == nil {
		return nil, errors.New("db is nil")
	}
	if limit <= 0 {
		return nil, nil
	}

	rows, err := db.Query(
		`SELECT user_name, fact
		FROM gemini_user_facts
		WHERE chat_id = ?
		ORDER BY RANDOM()
		LIMIT ?`,
		chatID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Printf("Error closing gemini user facts rows: %v", closeErr)
		}
	}()

	facts := make([]GeminiUserFact, 0, limit)
	for rows.Next() {
		var fact GeminiUserFact
		if err := rows.Scan(&fact.UserName, &fact.Fact); err != nil {
			return nil, err
		}
		facts = append(facts, fact)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return facts, nil
}

// CountGeminiUserFactsForUser returns how many facts one Telegram user owns in one chat.
func CountGeminiUserFactsForUser(db *sql.DB, chatID, userID int64) (int, error) {
	if db == nil {
		return 0, errors.New("db is nil")
	}
	if userID == 0 {
		return 0, nil
	}

	var count int
	err := db.QueryRow(
		"SELECT COUNT(*) FROM gemini_user_facts WHERE chat_id = ? AND user_id = ?",
		chatID, userID,
	).Scan(&count)
	if err != nil {
		return 0, err
	}
	return count, nil
}

// LoadGeminiUserFactsForUser returns up to limit random facts owned by one Telegram user in one chat.
func LoadGeminiUserFactsForUser(db *sql.DB, chatID, userID int64, limit int) ([]GeminiUserFact, error) {
	if db == nil {
		return nil, errors.New("db is nil")
	}
	if limit <= 0 || userID == 0 {
		return nil, nil
	}

	rows, err := db.Query(
		`SELECT user_name, fact
		FROM gemini_user_facts
		WHERE chat_id = ? AND user_id = ?
		ORDER BY RANDOM()`,
		chatID, userID,
	)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Printf("Error closing gemini user facts rows: %v", closeErr)
		}
	}()

	facts := make([]GeminiUserFact, 0, limit)
	seenFacts := make(map[string]struct{}, limit)
	for rows.Next() {
		var fact GeminiUserFact
		if err := rows.Scan(&fact.UserName, &fact.Fact); err != nil {
			return nil, err
		}
		factKey := strings.ToLower(fact.Fact)
		if _, exists := seenFacts[factKey]; exists {
			continue
		}
		seenFacts[factKey] = struct{}{}
		facts = append(facts, fact)
		if len(facts) == limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return facts, nil
}

func LoadGeminiMemoryContext(db *sql.DB, chatID int64, limit int, since time.Time) (string, error) {
	if db == nil {
		return "", errors.New("db is nil")
	}
	if limit <= 0 {
		return "", nil
	}

	const maxReactionQuoteChars = 160
	cutoff := since.UTC().Format(SQLiteTimestampLayout)
	rows, err := db.Query(
		`SELECT memory.role, memory.content, COALESCE(SUBSTR(target.content, 1, ?), '')
		FROM gemini_memories memory
		LEFT JOIN gemini_memories target ON memory.telegram_update_id IS NOT NULL
			AND target.chat_id = memory.chat_id AND target.telegram_message_id = memory.telegram_message_id
			AND target.role = 'bot' AND target.user_id = 0 AND target.telegram_update_id IS NULL AND target.created_at >= ?
		WHERE memory.chat_id = ? AND memory.created_at >= ? AND memory.content <> ''
		ORDER BY memory.created_at DESC, memory.id DESC
		LIMIT ?`,
		maxReactionQuoteChars, cutoff, chatID, cutoff, limit,
	)
	if err != nil {
		return "", err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Printf("Error closing gemini memory rows: %v", closeErr)
		}
	}()

	type memoryRow struct {
		role    string
		content string
		quote   string
	}

	memories := make([]memoryRow, 0, limit)
	for rows.Next() {
		var row memoryRow
		if err := rows.Scan(&row.role, &row.content, &row.quote); err != nil {
			return "", err
		}
		memories = append(memories, row)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if len(memories) == 0 {
		return "", nil
	}

	var b strings.Builder
	for i := len(memories) - 1; i >= 0; i-- {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(memories[i].role)
		b.WriteString(": ")
		b.WriteString(memories[i].content)
		if quote := strings.Join(strings.Fields(memories[i].quote), " "); quote != "" {
			b.WriteString(" «")
			b.WriteString(quote)
			b.WriteString("»")
		}
	}
	return b.String(), nil
}

func DeleteAllGeminiMemories(db *sql.DB) error {
	if db == nil {
		return errors.New("db is nil")
	}
	_, err := db.Exec("DELETE FROM gemini_memories")
	return err
}

// ForgetGeminiUser стирает всё, что бот помнит о пользователе в этом чате:
// сохранённые факты и его собственные реплики в краткосрочной памяти.
func ForgetGeminiUser(db *sql.DB, chatID int64, user *models.User) (int64, error) {
	if db == nil {
		return 0, errors.New("db is nil")
	}
	if user == nil {
		return 0, errors.New("user is nil")
	}

	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}

	var deletedFacts int64
	if user.ID != 0 {
		result, err := tx.Exec(
			"DELETE FROM gemini_user_facts WHERE chat_id = ? AND user_id = ?",
			chatID, user.ID,
		)
		if err != nil {
			_ = tx.Rollback()
			return 0, err
		}
		if deletedFacts, err = result.RowsAffected(); err != nil {
			_ = tx.Rollback()
			return 0, err
		}
	}

	if _, err := deleteGeminiMemoriesByAuthor(tx, chatID, user.ID); err != nil {
		_ = tx.Rollback()
		return 0, err
	}

	if _, err := deletePersonalGameJokesForUser(tx, chatID, user.ID, time.Now()); err != nil {
		_ = tx.Rollback()
		return 0, err
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return deletedFacts, nil
}

func deleteGeminiMemoriesByAuthor(exec SQLExecutor, chatID, userID int64) (int64, error) {
	if userID == 0 {
		return 0, nil
	}

	result, err := exec.Exec("DELETE FROM gemini_memories WHERE chat_id = ? AND user_id = ?", chatID, userID)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func DeleteOldGeminiMemories(db *sql.DB, olderThan time.Time) error {
	if db == nil {
		return errors.New("db is nil")
	}
	_, err := db.Exec("DELETE FROM gemini_memories WHERE created_at < ?", olderThan.UTC().Format(SQLiteTimestampLayout))
	return err
}

func NextGeminiMemoryCleanupAt(now time.Time) time.Time {
	next := time.Date(now.Year(), now.Month(), now.Day(), 3, 0, 0, 0, now.Location())
	if !next.After(now) {
		next = next.Add(24 * time.Hour)
	}
	return next
}

func StartGeminiMemoryCleanupRoutine(db *sql.DB, nowFn func() time.Time) {
	if nowFn == nil {
		nowFn = time.Now
	}

	go func() {
		for {
			now := nowFn()
			next := NextGeminiMemoryCleanupAt(now)
			timer := time.NewTimer(time.Until(next))
			<-timer.C
			timer.Stop()

			cutoff := nowFn().Add(-GeminiMemoryWindow)
			if err := DeleteOldGeminiMemories(db, cutoff); err != nil {
				log.Printf("Gemini memories cleanup failed: %v", err)
			} else {
				log.Printf("Gemini memories cleanup completed at %s", next.Format(time.RFC3339))
			}
		}
	}()
}

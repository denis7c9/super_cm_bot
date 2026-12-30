package storage_test

import (
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/denis7c9/super_cm_bot/internal/storage"
	"github.com/denis7c9/super_cm_bot/internal/testutil"
	"github.com/go-telegram/bot/models"
)

func setupGameJokesDB(t *testing.T) *sql.DB {
	t.Helper()
	_, teardown := testutil.SetupTestEnvironment(t, false)
	t.Cleanup(teardown)

	db, err := storage.InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Fatalf("close db: %v", err)
		}
	})
	return db
}

func TestGameJokes_PriorityIsolationAndExpiration(t *testing.T) {
	db := setupGameJokesDB(t)
	now := time.Date(2026, time.December, 30, 10, 0, 0, 0, time.UTC)
	validExp := now.Add(24 * time.Hour)
	expiredExp := now.Add(-time.Minute)

	const (
		chatA = int64(-1001)
		chatB = int64(-1002)
		user1 = int64(101)
		user2 = int64(102)
	)

	// Personal jokes for user1 in chatA, shared in chatA, personal for user2 in chatA, and personal for user1 in chatB.
	if saved, discarded, err := storage.SaveGameJokeBatch(db, chatA, user1, "2026-12-30", 0, map[string][]string{
		storage.GameJokePenAddSmall: {"Личная шутка юзера один!"},
	}, now, validExp); err != nil || discarded || saved != 1 {
		t.Fatalf("save user1 chatA: saved=%d discarded=%v err=%v", saved, discarded, err)
	}
	if saved, discarded, err := storage.SaveGameJokeBatch(db, chatA, 0, "2026-12-30", 0, map[string][]string{
		storage.GameJokePenAddSmall: {"Общая шутка чата А!"},
	}, now, validExp); err != nil || discarded || saved != 1 {
		t.Fatalf("save shared chatA: saved=%d discarded=%v err=%v", saved, discarded, err)
	}
	if saved, discarded, err := storage.SaveGameJokeBatch(db, chatA, user2, "2026-12-30", 0, map[string][]string{
		storage.GameJokePenAddSmall: {"Личная шутка юзера два!"},
	}, now, validExp); err != nil || discarded || saved != 1 {
		t.Fatalf("save user2 chatA: saved=%d discarded=%v err=%v", saved, discarded, err)
	}
	if saved, discarded, err := storage.SaveGameJokeBatch(db, chatB, user1, "2026-12-30", 0, map[string][]string{
		storage.GameJokePenAddSmall: {"Шутка из другого чата!"},
	}, now, validExp); err != nil || discarded || saved != 1 {
		t.Fatalf("save user1 chatB: saved=%d discarded=%v err=%v", saved, discarded, err)
	}

	// Expired joke for user1 in chatA for pen_zero must never be popped.
	if _, _, err := storage.SaveGameJokeBatch(db, chatA, user1, "2026-12-29", 0, map[string][]string{
		storage.GameJokePenZero: {"Протухшая шутка про ноль."},
	}, now.Add(-48*time.Hour), expiredExp); err != nil {
		t.Fatalf("save expired joke: %v", err)
	}

	// 1. User1 in chatA gets personal joke first.
	got, personal, ok, err := storage.PopGameJokeForPlayer(db, chatA, user1, storage.GameJokePenAddSmall, now)
	if err != nil || !ok || !personal || got != "Личная шутка юзера один!" {
		t.Fatalf("pop 1 = (%q, personal=%v, ok=%v, err=%v), want personal joke", got, personal, ok, err)
	}
	// 2. Personal exhausted -> falls back to shared in chatA (must NOT see user2 or chatB).
	got, personal, ok, err = storage.PopGameJokeForPlayer(db, chatA, user1, storage.GameJokePenAddSmall, now)
	if err != nil || !ok || personal || got != "Общая шутка чата А!" {
		t.Fatalf("pop 2 = (%q, personal=%v, ok=%v, err=%v), want shared joke", got, personal, ok, err)
	}
	// 3. Shared exhausted -> returns ok=false (user2 and chatB remain untouched).
	got, personal, ok, err = storage.PopGameJokeForPlayer(db, chatA, user1, storage.GameJokePenAddSmall, now)
	if err != nil || ok || personal || got != "" {
		t.Fatalf("pop 3 = (%q, personal=%v, ok=%v, err=%v), want empty fallback", got, personal, ok, err)
	}

	// User2 in chatA and user1 in chatB still have their isolated jokes.
	got, personal, ok, err = storage.PopGameJokeForPlayer(db, chatA, user2, storage.GameJokePenAddSmall, now)
	if err != nil || !ok || !personal || got != "Личная шутка юзера два!" {
		t.Fatalf("user2 pop = (%q, personal=%v, ok=%v, err=%v)", got, personal, ok, err)
	}
	got, personal, ok, err = storage.PopGameJokeForPlayer(db, chatB, user1, storage.GameJokePenAddSmall, now)
	if err != nil || !ok || !personal || got != "Шутка из другого чата!" {
		t.Fatalf("chatB pop = (%q, personal=%v, ok=%v, err=%v)", got, personal, ok, err)
	}

	// Expired joke is skipped and removed by DeleteExpiredGameJokes.
	got, personal, ok, err = storage.PopGameJokeForPlayer(db, chatA, user1, storage.GameJokePenZero, now)
	if err != nil || ok || personal || got != "" {
		t.Fatalf("expired joke must not pop, got (%q, personal=%v, ok=%v, err=%v)", got, personal, ok, err)
	}
	deleted, err := storage.DeleteExpiredGameJokes(db, now)
	if err != nil || deleted != 1 {
		t.Fatalf("DeleteExpiredGameJokes = (%d, %v), want (1, nil)", deleted, err)
	}
}

func TestGameJokes_ConcurrentAtomicPopNoDuplicates(t *testing.T) {
	db := setupGameJokesDB(t)
	now := time.Date(2026, time.December, 30, 10, 0, 0, 0, time.UTC)
	exp := now.Add(24 * time.Hour)
	const (
		chatID = int64(-2001)
		userID = int64(501)
	)

	// 3 personal + 3 shared = 6 unique jokes total in pen_add_big.
	personal := []string{"Персональная один!", "Персональная два!", "Персональная три!"}
	shared := []string{"Общая один!", "Общая два!", "Общая три!"}
	if _, _, err := storage.SaveGameJokeBatch(db, chatID, userID, "2026-12-30", 0, map[string][]string{
		storage.GameJokePenAddBig: personal,
	}, now, exp); err != nil {
		t.Fatalf("save personal: %v", err)
	}
	if _, _, err := storage.SaveGameJokeBatch(db, chatID, 0, "2026-12-30", 0, map[string][]string{
		storage.GameJokePenAddBig: shared,
	}, now, exp); err != nil {
		t.Fatalf("save shared: %v", err)
	}

	const workers = 16
	results := make(chan string, workers)
	errs := make(chan error, workers)
	start := make(chan struct{})

	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			joke, _, ok, err := storage.PopGameJokeForPlayer(db, chatID, userID, storage.GameJokePenAddBig, now)
			if err != nil {
				errs <- err
				return
			}
			if ok {
				results <- joke
			}
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	close(errs)

	for err := range errs {
		t.Fatalf("concurrent pop error: %v", err)
	}

	seen := make(map[string]int)
	for joke := range results {
		seen[joke]++
		if seen[joke] > 1 {
			t.Fatalf("duplicate joke popped concurrently: %q", joke)
		}
	}
	if len(seen) != 6 {
		t.Fatalf("popped %d unique jokes, want 6: %v", len(seen), seen)
	}
}

func TestGameJokes_ForgetMeDeletesPersonalAndRejectsStaleBatch(t *testing.T) {
	db := setupGameJokesDB(t)
	now := time.Date(2026, time.December, 30, 10, 0, 0, 0, time.UTC)
	exp := now.Add(24 * time.Hour)
	const (
		chatID = int64(-3001)
		user1  = int64(701)
		user2  = int64(702)
	)

	// Seed existing jokes for user1, user2, and shared.
	if _, _, err := storage.SaveGameJokeBatch(db, chatID, user1, "2026-12-29", 0, map[string][]string{
		storage.GameJokeGiga: {"Старая личная шутка про кота!"},
	}, now, exp); err != nil {
		t.Fatalf("save user1: %v", err)
	}
	if _, _, err := storage.SaveGameJokeBatch(db, chatID, user2, "2026-12-29", 0, map[string][]string{
		storage.GameJokeGiga: {"Личная шутка второго игрока!"},
	}, now, exp); err != nil {
		t.Fatalf("save user2: %v", err)
	}
	if _, _, err := storage.SaveGameJokeBatch(db, chatID, 0, "2026-12-29", 0, map[string][]string{
		storage.GameJokeGiga: {"Общая шутка для всех!"},
	}, now, exp); err != nil {
		t.Fatalf("save shared: %v", err)
	}

	// Capture forgetVersion BEFORE /forgetme (simulating in-flight generation).
	_, beforeVersion, err := storage.GetGameJokeState(db, chatID, user1)
	if err != nil {
		t.Fatalf("GetGameJokeState: %v", err)
	}

	// User1 calls /forgetme.
	if _, err := storage.ForgetGeminiUser(db, chatID, &models.User{ID: user1, FirstName: "Denis"}); err != nil {
		t.Fatalf("ForgetGeminiUser: %v", err)
	}

	// User1 personal jokes are gone; user2 and shared remain.
	if c, err := storage.CountGameJokes(db, chatID, user1); err != nil || c != 0 {
		t.Fatalf("user1 jokes after /forgetme = %d (err=%v), want 0", c, err)
	}
	if c, err := storage.CountGameJokes(db, chatID, user2); err != nil || c != 1 {
		t.Fatalf("user2 jokes after user1 /forgetme = %d (err=%v), want 1", c, err)
	}
	if c, err := storage.CountGameJokes(db, chatID, 0); err != nil || c != 1 {
		t.Fatalf("shared jokes after user1 /forgetme = %d (err=%v), want 1", c, err)
	}

	// Stale batch with beforeVersion MUST be discarded!
	saved, discarded, err := storage.SaveGameJokeBatch(db, chatID, user1, "2026-12-30", beforeVersion, map[string][]string{
		storage.GameJokeGiga: {"Шутка из забытого факта про кота!"},
	}, now, exp)
	if err != nil || !discarded || saved != 0 {
		t.Fatalf("stale batch = (saved=%d, discarded=%v, err=%v), want (0, true, nil)", saved, discarded, err)
	}
	if c, err := storage.CountGameJokes(db, chatID, user1); err != nil || c != 0 {
		t.Fatalf("stale batch leaked jokes into DB: count=%d err=%v", c, err)
	}

	// Fresh batch with updated forgetVersion succeeds.
	_, afterVersion, err := storage.GetGameJokeState(db, chatID, user1)
	if err != nil || afterVersion <= beforeVersion {
		t.Fatalf("afterVersion = %d (before=%d, err=%v)", afterVersion, beforeVersion, err)
	}
	saved, discarded, err = storage.SaveGameJokeBatch(db, chatID, user1, "2026-12-30", afterVersion, map[string][]string{
		storage.GameJokeGiga: {"Новая чистая шутка без старых фактов!"},
	}, now, exp)
	if err != nil || discarded || saved != 1 {
		t.Fatalf("fresh batch = (saved=%d, discarded=%v, err=%v), want (1, false, nil)", saved, discarded, err)
	}
}

func TestLoadActiveGameJokePlayers_FiltersInactiveAndOtherChats(t *testing.T) {
	db := setupGameJokesDB(t)
	const (
		chatA = int64(-4001)
		chatB = int64(-4002)
	)

	_, err := db.Exec(`
		INSERT INTO pens (tg_pen_id, tg_chat_id, pen_name, pen_length, handsome_count, unhandsome_count, is_active)
		VALUES
			(10, ?, 'denis_u', 42, 3, 1, TRUE),
			(11, ?, 'bob_u', 15, 0, 2, TRUE),
			(12, ?, 'archived_u', 99, 5, 5, FALSE),
			(13, ?, 'other_chat_u', 77, 1, 0, TRUE)`,
		chatA, chatA, chatA, chatB,
	)
	if err != nil {
		t.Fatalf("seed pens: %v", err)
	}
	storage.RememberChatMember(db, chatA, &models.User{ID: 10, FirstName: "Денис", Username: "denis_u"})

	players, err := storage.LoadActiveGameJokePlayers(db, chatA)
	if err != nil {
		t.Fatalf("LoadActiveGameJokePlayers: %v", err)
	}
	if len(players) != 2 {
		t.Fatalf("expected 2 active players in chatA, got %d: %+v", len(players), players)
	}
	if players[0].UserID != 10 || players[0].DisplayName != "Денис" || players[0].PenSize != 42 || players[0].GigaCount != 3 || players[0].UnhCount != 1 {
		t.Fatalf("unexpected player[0]: %+v", players[0])
	}
	if players[1].UserID != 11 || players[1].DisplayName != "bob_u" || players[1].PenSize != 15 {
		t.Fatalf("unexpected player[1]: %+v", players[1])
	}
}

func TestSaveGameJokeBatch_CapsPerCategoryKeepingNewest(t *testing.T) {
	db := setupGameJokesDB(t)
	now := time.Date(2026, time.December, 30, 10, 0, 0, 0, time.UTC)
	exp := now.Add(24 * time.Hour)

	jokes := make([]string, 0, 5)
	for i := 1; i <= 5; i++ {
		jokes = append(jokes, fmt.Sprintf("Шутка номер %d для теста лимита!", i))
	}
	if _, _, err := storage.SaveGameJokeBatch(db, -5001, 0, "2026-12-30", 0, map[string][]string{
		storage.GameJokePenZero: jokes, // target = 2
	}, now, exp); err != nil {
		t.Fatalf("save: %v", err)
	}
	count, err := storage.CountGameJokes(db, -5001, 0)
	if err != nil || count != 2 {
		t.Fatalf("count = %d (err=%v), want 2", count, err)
	}
}

func TestClaimGameJokeRetryAttempt_AtomicEligibilityChecks(t *testing.T) {
	db := setupGameJokesDB(t)
	const (
		chatID = int64(-6001)
		dayKey = "2026-12-30"
	)
	now := time.Date(2026, time.December, 30, 8, 0, 0, 0, time.UTC)

	// Shared set (user_id=0): eligible -> first claim succeeds, second returns false.
	if err := storage.MarkGameJokeRetryEligible(db, chatID, 0, dayKey, 0, now); err != nil {
		t.Fatalf("mark shared retry eligible: %v", err)
	}
	claimed, err := storage.ClaimGameJokeRetryAttempt(db, chatID, 0, dayKey, 0, now)
	if err != nil || !claimed {
		t.Fatalf("shared first claim = (%v, %v), want (true, nil)", claimed, err)
	}
	claimed, err = storage.ClaimGameJokeRetryAttempt(db, chatID, 0, dayKey, 0, now)
	if err != nil || claimed {
		t.Fatalf("shared duplicate claim = (%v, %v), want (false, nil)", claimed, err)
	}

	// Player 1: /forgetme runs between reading forget_version and claiming retry.
	if err := storage.MarkGameJokeRetryEligible(db, chatID, 1, dayKey, 0, now); err != nil {
		t.Fatalf("mark player 1 retry eligible: %v", err)
	}
	if _, err := storage.ForgetGeminiUser(db, chatID, &models.User{ID: 1, FirstName: "Alice"}); err != nil {
		t.Fatalf("forget player 1: %v", err)
	}
	claimed, err = storage.ClaimGameJokeRetryAttempt(db, chatID, 1, dayKey, 0, now)
	if err != nil || claimed {
		t.Fatalf("forgotten player claim with stale version = (%v, %v), want (false, nil)", claimed, err)
	}
	claimed, err = storage.ClaimGameJokeRetryAttempt(db, chatID, 1, dayKey, 1, now)
	if err != nil || claimed {
		t.Fatalf("forgotten player claim with new version = (%v, %v), want (false, nil)", claimed, err)
	}

	// Player 2: retry_forget_version mismatch rejected even if retry_eligible_day matches.
	if err := storage.MarkGameJokeRetryEligible(db, chatID, 2, dayKey, 0, now); err != nil {
		t.Fatalf("mark player 2 retry eligible: %v", err)
	}
	if _, err := db.Exec(`UPDATE game_joke_state SET forget_version = 2 WHERE chat_id = ? AND user_id = 2`, chatID); err != nil {
		t.Fatalf("bump player 2 forget_version: %v", err)
	}
	claimed, err = storage.ClaimGameJokeRetryAttempt(db, chatID, 2, dayKey, 0, now)
	if err != nil || claimed {
		t.Fatalf("version-mismatch claim (stale expected) = (%v, %v), want (false, nil)", claimed, err)
	}
	claimed, err = storage.ClaimGameJokeRetryAttempt(db, chatID, 2, dayKey, 2, now)
	if err != nil || claimed {
		t.Fatalf("version-mismatch claim (retry_forget_version differs) = (%v, %v), want (false, nil)", claimed, err)
	}

	// Player 3: already generated today rejected.
	if err := storage.MarkGameJokeRetryEligible(db, chatID, 3, dayKey, 0, now); err != nil {
		t.Fatalf("mark player 3 retry eligible: %v", err)
	}
	if _, err := db.Exec(`UPDATE game_joke_state SET last_generated_day = ? WHERE chat_id = ? AND user_id = 3`, dayKey, chatID); err != nil {
		t.Fatalf("mark player 3 generated: %v", err)
	}
	claimed, err = storage.ClaimGameJokeRetryAttempt(db, chatID, 3, dayKey, 0, now)
	if err != nil || claimed {
		t.Fatalf("already-generated player claim = (%v, %v), want (false, nil)", claimed, err)
	}

	// Player 4: yesterday's retry_eligible_day rejected.
	if err := storage.MarkGameJokeRetryEligible(db, chatID, 4, "2026-12-29", 0, now); err != nil {
		t.Fatalf("mark player 4 yesterday eligible: %v", err)
	}
	claimed, err = storage.ClaimGameJokeRetryAttempt(db, chatID, 4, dayKey, 0, now)
	if err != nil || claimed {
		t.Fatalf("yesterday player claim = (%v, %v), want (false, nil)", claimed, err)
	}

	// Player 5: valid eligible player succeeds once and writes retry_attempt_day.
	if err := storage.MarkGameJokeRetryEligible(db, chatID, 5, dayKey, 0, now); err != nil {
		t.Fatalf("mark player 5 retry eligible: %v", err)
	}
	claimed, err = storage.ClaimGameJokeRetryAttempt(db, chatID, 5, dayKey, 0, now)
	if err != nil || !claimed {
		t.Fatalf("player 5 valid claim = (%v, %v), want (true, nil)", claimed, err)
	}
	st, err := storage.GetGameJokeFullState(db, chatID, 5)
	if err != nil {
		t.Fatalf("get player 5 state: %v", err)
	}
	if st.RetryAttemptDay != dayKey {
		t.Fatalf("player 5 retry_attempt_day = %q, want %q", st.RetryAttemptDay, dayKey)
	}
}

func TestGameJokeRetryPassLifecycle(t *testing.T) {
	db := setupGameJokesDB(t)
	const (
		chatID = int64(-6002)
		dayKey = "2026-12-30"
	)
	retryAt := time.Date(2026, time.December, 30, 8, 0, 0, 0, time.UTC)

	if eff, sched, err := storage.ScheduleGameJokeRetryPass(db, chatID, dayKey, retryAt); err != nil || !sched || !eff.Equal(retryAt) {
		t.Fatalf("schedule = (%v, %v, %v), want (%v, true, nil)", eff, sched, err, retryAt)
	}
	if claimed, err := storage.ClaimGameJokeRetryPass(db, chatID, dayKey, retryAt.Add(-time.Second)); err != nil || claimed {
		t.Fatalf("early claim = (%v, %v), want (false, nil)", claimed, err)
	}
	if claimed, err := storage.ClaimGameJokeRetryPass(db, chatID, dayKey, retryAt); err != nil || !claimed {
		t.Fatalf("due claim = (%v, %v), want (true, nil)", claimed, err)
	}
	st, found, err := storage.GetGameJokeRetryPassState(db, chatID, dayKey)
	if err != nil || !found || st.StartedAt.IsZero() || !st.CompletedAt.IsZero() {
		t.Fatalf("after claim state = (%+v, found=%v, err=%v)", st, found, err)
	}
	if err := storage.CompleteGameJokeRetryPass(db, chatID, dayKey, retryAt.Add(time.Minute)); err != nil {
		t.Fatalf("complete retry pass: %v", err)
	}
	st, found, err = storage.GetGameJokeRetryPassState(db, chatID, dayKey)
	if err != nil || !found || st.CompletedAt.IsZero() {
		t.Fatalf("after complete state = (%+v, found=%v, err=%v)", st, found, err)
	}
	if eff, sched, err := storage.ScheduleGameJokeRetryPass(db, chatID, dayKey, retryAt.Add(time.Hour)); err != nil || sched || !eff.IsZero() {
		t.Fatalf("reschedule after complete = (%v, %v, %v), want (zero, false, nil)", eff, sched, err)
	}
	if claimed, err := storage.ClaimGameJokeRetryPass(db, chatID, dayKey, retryAt.Add(time.Hour)); err != nil || claimed {
		t.Fatalf("claim after complete = (%v, %v), want (false, nil)", claimed, err)
	}
}

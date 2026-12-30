package game

import (
	"bytes"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/holiday"
	"github.com/denis1011101/super_cm_bot/internal/storage"
	"github.com/denis1011101/super_cm_bot/internal/testutil"
	"github.com/denis1011101/super_cm_bot/internal/tg"
	"github.com/go-telegram/bot/models"
)

func TestPenJokeCategory_CoversAllOutcomesAndMultipliers(t *testing.T) {
	cases := []struct {
		name   string
		result SpinResult
		want   string
	}{
		{"add_1", SpinResult{ResultType: "ADD", Size: 1}, storage.GameJokePenAddSmall},
		{"add_2", SpinResult{ResultType: "ADD", Size: 2}, storage.GameJokePenAddSmall},
		{"add_3", SpinResult{ResultType: "ADD", Size: 3}, storage.GameJokePenAddBig},
		{"add_holiday_15", SpinResult{ResultType: "ADD", Size: 15}, storage.GameJokePenAddBig},
		{"diff_1", SpinResult{ResultType: "DIFF", Size: -1}, storage.GameJokePenDiffSmall},
		{"diff_2", SpinResult{ResultType: "DIFF", Size: -2}, storage.GameJokePenDiffSmall},
		{"diff_3", SpinResult{ResultType: "DIFF", Size: -3}, storage.GameJokePenDiffBig},
		{"diff_holiday_20", SpinResult{ResultType: "DIFF", Size: -20}, storage.GameJokePenDiffBig},
		{"zero", SpinResult{ResultType: "ZERO", Size: 0}, storage.GameJokePenZero},
		{"reset", SpinResult{ResultType: "RESET", Size: -50}, storage.GameJokePenReset},
		{"swap", SpinResult{ResultType: "SWAP"}, storage.GameJokePenSwap},
	}

	for _, tc := range cases {
		if got := penJokeCategory(tc.result); got != tc.want {
			t.Errorf("%s: penJokeCategory(%+v) = %q, want %q", tc.name, tc.result, got, tc.want)
		}
	}
}

func TestPenUsesPersonalThenSharedThenHardcodedWithNoNetwork(t *testing.T) {
	t.Chdir(t.TempDir())
	db, err := storage.InitDB()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	// Fail any accidental HTTP call during game execution.
	origTransport := http.DefaultTransport
	http.DefaultTransport = testutil.RoundTripFunc(func(_ *http.Request) (*http.Response, error) {
		t.Error("unexpected network call during /pen")
		return nil, errors.New("network disabled")
	})
	t.Cleanup(func() { http.DefaultTransport = origTransport })

	const (
		chatID = int64(-6001)
		userID = int64(1)
	)
	if _, err := db.Exec(
		`INSERT INTO pens (tg_pen_id, tg_chat_id, pen_name, pen_length, is_active, pen_last_update_at)
		VALUES (?, ?, 'alice', 20, TRUE, NULL)`,
		userID, chatID,
	); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	exp := now.Add(24 * time.Hour)
	if _, _, err := storage.SaveGameJokeBatch(db, chatID, userID, "2026-12-30", 0, map[string][]string{
		storage.GameJokePenAddBig: {"Личная шутка про большой рост!"},
	}, now, exp); err != nil {
		t.Fatal(err)
	}
	if _, _, err := storage.SaveGameJokeBatch(db, chatID, 0, "2026-12-30", 0, map[string][]string{
		storage.GameJokePenAddBig: {"Общая шутка про большой рост!"},
	}, now, exp); err != nil {
		t.Fatal(err)
	}

	svc := NewService(db, nil, 0)
	add4 := func(storage.Pen) SpinResult { return SpinResult{ResultType: "ADD", Size: 4} }

	// 1. Personal joke used; Go formats +4 см and new size 24 см.
	reply1, err := svc.spinPen(userID, chatID, holiday.None, add4)
	if err != nil {
		t.Fatalf("spin 1 error: %v", err)
	}
	if !strings.Contains(reply1, "Личная шутка про большой рост!") || !strings.Contains(reply1, "+4 см.") || !strings.Contains(reply1, "Твой сайз: 24 см") {
		t.Fatalf("spin 1 reply = %q", reply1)
	}

	// Reset cooldown for next spin.
	if _, err := db.Exec("UPDATE pens SET pen_last_update_at = NULL WHERE tg_pen_id = ?", userID); err != nil {
		t.Fatal(err)
	}

	// 2. Shared joke used with Christmas holiday decoration.
	reply2, err := svc.spinPen(userID, chatID, holiday.Christmas, func(storage.Pen) SpinResult {
		return SpinResult{ResultType: "ADD", Size: 4}
	})
	if err != nil {
		t.Fatalf("spin 2 error: %v", err)
	}
	if !strings.HasPrefix(reply2, "🎁 ") || !strings.Contains(reply2, "Общая шутка про большой рост!") || !strings.Contains(reply2, "Твой рождественский сайз:") {
		t.Fatalf("spin 2 reply = %q", reply2)
	}

	// Reset cooldown for third spin.
	if _, err := db.Exec("UPDATE pens SET pen_last_update_at = NULL WHERE tg_pen_id = ?", userID); err != nil {
		t.Fatal(err)
	}

	// 3. Cache exhausted -> falls back to hardcoded message.
	reply3, err := svc.spinPen(userID, chatID, holiday.None, add4)
	if err != nil {
		t.Fatalf("spin 3 error: %v", err)
	}
	if !strings.Contains(reply3, "подходишь к делу серьезно") {
		t.Fatalf("spin 3 expected hardcoded fallback, got %q", reply3)
	}
}

func TestPenSwapCachedJokePreservesPartnerAndSizes(t *testing.T) {
	t.Chdir(t.TempDir())
	db, err := storage.InitDB()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	const chatID = int64(-6002)
	if _, err := db.Exec(`
		INSERT INTO pens (tg_pen_id, tg_chat_id, pen_name, pen_length, is_active, pen_last_update_at)
		VALUES
			(1, ?, 'alice', 23, TRUE, NULL),
			(2, ?, 'bob', 71, TRUE, '2026-01-01 10:00:00')`,
		chatID, chatID,
	); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	if _, _, err := storage.SaveGameJokeBatch(db, chatID, 1, "2026-12-30", 0, map[string][]string{
		storage.GameJokePenSwap: {"Поменялись судьбами как в кино!"},
	}, now, now.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}

	svc := NewService(db, nil, 0)
	swap := func(storage.Pen) SpinResult { return SpinResult{ResultType: "SWAP"} }
	reply, err := svc.spinPen(1, chatID, holiday.NewYear, swap)
	if err != nil {
		t.Fatalf("spinPen swap error: %v", err)
	}
	for _, want := range []string{"Поменялись судьбами как в кино!", "@bob", "23 см", "Твой новогодний сайз: 71 см"} {
		if !strings.Contains(reply, want) {
			t.Fatalf("swap reply missing %q: %q", want, reply)
		}
	}
}

func TestGigaAndUnhCachedReplyFormatting(t *testing.T) {
	gigaReply := formatGigaCachedReply(storage.Member{ID: 7, Name: "denis"}, "Волчара в деле! 🐺", 9, 51, holiday.NewYear)
	for _, want := range []string{"🎄 ", "Гигачад дня — @denis!", "Волчара в деле! 🐺", "+9 см.", "Теперь 51 см."} {
		if !strings.Contains(gigaReply, want) {
			t.Fatalf("giga reply missing %q: %q", want, gigaReply)
		}
	}

	unhReply := formatUnhCachedReply(storage.Member{ID: 8, Name: "bob"}, "Спалился на ровном месте 🕵️‍♂️", SpinResult{ResultType: "DIFF", Size: -3}, 12, holiday.None)
	for _, want := range []string{"Пидор дня — @bob!", "Спалился на ровном месте 🕵️‍♂️", "-3 см.", "Теперь 12 см."} {
		if !strings.Contains(unhReply, want) {
			t.Fatalf("unh reply missing %q: %q", want, unhReply)
		}
	}

	unhReset := formatUnhCachedReply(storage.Member{ID: 8, Name: ""}, "Обнуление по полной!", SpinResult{ResultType: "RESET", Size: -15}, 0, holiday.Christmas)
	for _, want := range []string{"🎁 ", "Пидор дня — игрок 8!", "Обнуление по полной!", "Обнуление (-15 см).", "Теперь 0 см."} {
		if !strings.Contains(unhReset, want) {
			t.Fatalf("unh reset reply missing %q: %q", want, unhReset)
		}
	}
}

func TestChooseGigaAndUnh_UseActualSelectedPlayerPersonalJokeWithoutNetwork(t *testing.T) {
	t.Chdir(t.TempDir())
	db, err := storage.InitDB()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	origTransport := http.DefaultTransport
	http.DefaultTransport = testutil.RoundTripFunc(func(_ *http.Request) (*http.Response, error) {
		t.Error("unexpected network call during /giga or /unh")
		return nil, errors.New("network disabled")
	})
	t.Cleanup(func() { http.DefaultTransport = origTransport })

	const chatID = int64(-6003)
	if _, err := db.Exec(`
		INSERT INTO pens (tg_pen_id, tg_chat_id, pen_name, pen_length, handsome_count, unhandsome_count, is_active)
		VALUES
			(1, ?, 'alice', 30, 0, 0, TRUE),
			(2, ?, 'bob', 30, 0, 0, TRUE)`,
		chatID, chatID,
	); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	exp := now.Add(24 * time.Hour)
	// Give distinct personal jokes to alice and bob so whichever is randomly chosen must receive THEIR OWN joke.
	for _, p := range []struct {
		id   int64
		name string
	}{{1, "alice"}, {2, "bob"}} {
		if _, _, err := storage.SaveGameJokeBatch(db, chatID, p.id, "2026-12-30", 0, map[string][]string{
			storage.GameJokeGiga: {"Персональный гига для " + p.name + "!"},
			storage.GameJokeUnh:  {"Персональный анх для " + p.name + "!"},
		}, now, exp); err != nil {
			t.Fatal(err)
		}
	}

	// Retry up to 5 times in case the 1% skip action triggers.
	var gigaReply string
	for range 5 {
		msg, completed := chooseGiga(db, chatID)
		if completed && strings.Contains(msg, "Гигачад дня") {
			gigaReply = msg
			break
		}
	}
	if gigaReply == "" {
		t.Fatal("expected cached giga reply")
	}
	if strings.Contains(gigaReply, "@alice") && !strings.Contains(gigaReply, "Персональный гига для alice!") {
		t.Fatalf("alice received wrong personal joke: %q", gigaReply)
	}
	if strings.Contains(gigaReply, "@bob") && !strings.Contains(gigaReply, "Персональный гига для bob!") {
		t.Fatalf("bob received wrong personal joke: %q", gigaReply)
	}

	var unhReply string
	for range 5 {
		msg, completed := chooseUnhandsome(db, chatID)
		if completed && strings.Contains(msg, "Пидор дня") {
			unhReply = msg
			break
		}
	}
	if unhReply == "" {
		t.Fatal("expected cached unh reply")
	}
	if strings.Contains(unhReply, "@alice") && !strings.Contains(unhReply, "Персональный анх для alice!") {
		t.Fatalf("alice received wrong unh joke: %q", unhReply)
	}
	if strings.Contains(unhReply, "@bob") && !strings.Contains(unhReply, "Персональный анх для bob!") {
		t.Fatalf("bob received wrong unh joke: %q", unhReply)
	}
}

func TestPersonalJokesRedactedFromMemoryAndLogsPreservingNormalMemoryAndReactions(t *testing.T) {
	t.Chdir(t.TempDir())
	db, err := storage.InitDB()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	var (
		mu       sync.Mutex
		sentMsgs []string
		nextID   = 500
	)
	tgClient := &http.Client{Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"ok":true,"result":{"id":999,"is_bot":true,"first_name":"TestBot"}}`
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			mu.Lock()
			sentMsgs = append(sentMsgs, r.FormValue("text"))
			msgID := nextID
			nextID++
			mu.Unlock()
			body = `{"ok":true,"result":{"message_id":` + strings.TrimSpace(string(rune('0'+msgID%10))) + `01,"date":0,"chat":{"id":-6010,"type":"group"},"text":"ok"}}`
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    r,
		}, nil
	})}
	bot := testutil.NewMockTelegramBot(t, tgClient)
	messenger := tg.NewMessenger(bot, db)

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	const (
		chatID     = int64(-6010)
		user1      = int64(1)
		user2      = int64(2)
		factMarker = "УНИКАЛЬНЫЙ_МАРКЕР_ФАКТА_КОТ"
		sharedText = "ОБЩАЯ_ШУТКА_ДЛЯ_ПАМЯТИ"
	)
	if _, err := db.Exec(`
		INSERT INTO pens (tg_pen_id, tg_chat_id, pen_name, pen_length, handsome_count, unhandsome_count, is_active, pen_last_update_at)
		VALUES
			(1, ?, 'alice', 20, 0, 0, TRUE, NULL),
			(2, ?, 'bob', 20, 0, 0, TRUE, NULL)`,
		chatID, chatID,
	); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	exp := now.Add(24 * time.Hour)
	// Seed personal jokes with factMarker for ALL pen categories and giga/unh for both users.
	personalBatch := map[string][]string{
		storage.GameJokePenAddSmall:  {"Личная шутка " + factMarker + "!"},
		storage.GameJokePenAddBig:    {"Личная шутка " + factMarker + "!"},
		storage.GameJokePenDiffSmall: {"Личная шутка " + factMarker + "!"},
		storage.GameJokePenDiffBig:   {"Личная шутка " + factMarker + "!"},
		storage.GameJokePenZero:      {"Личная шутка " + factMarker + "!"},
		storage.GameJokePenReset:     {"Личная шутка " + factMarker + "!"},
		storage.GameJokePenSwap:      {"Личная шутка " + factMarker + "!"},
		storage.GameJokeGiga:         {"Личный гига " + factMarker + "!"},
		storage.GameJokeUnh:          {"Личный анх " + factMarker + "!"},
	}
	for _, uid := range []int64{user1, user2} {
		if _, _, err := storage.SaveGameJokeBatch(db, chatID, uid, "2026-12-30", 0, personalBatch, now, exp); err != nil {
			t.Fatal(err)
		}
	}
	// Shared joke for normal-memory verification on user2's /pen after personal is cleared.
	sharedBatch := map[string][]string{
		storage.GameJokePenAddSmall:  {sharedText + "!"},
		storage.GameJokePenAddBig:    {sharedText + "!"},
		storage.GameJokePenDiffSmall: {sharedText + "!"},
		storage.GameJokePenDiffBig:   {sharedText + "!"},
		storage.GameJokePenZero:      {sharedText + "!"},
		storage.GameJokePenReset:     {sharedText + "!"},
		storage.GameJokePenSwap:      {sharedText + "!"},
	}
	if _, _, err := storage.SaveGameJokeBatch(db, chatID, 0, "2026-12-30", 0, sharedBatch, now, exp); err != nil {
		t.Fatal(err)
	}

	svc := NewService(db, messenger, time.Millisecond)

	// 1. Manual /pen for user1 -> sends full personal joke to Telegram, redacts memory & logs.
	svc.HandleSpin(models.Update{Message: &models.Message{
		ID:   10,
		Chat: models.Chat{ID: chatID},
		From: &models.User{ID: user1, Username: "alice"},
	}})

	// 2. Manual /giga and automatic /unh via runSelection.
	for range 5 {
		svc.ChooseGiga(models.Update{Message: &models.Message{
			ID:   11,
			Chat: models.Chat{ID: chatID},
			From: &models.User{ID: user1, Username: "alice"},
		}})
		var gigaCount int
		_ = db.QueryRow("SELECT SUM(handsome_count) FROM pens WHERE tg_chat_id = ?", chatID).Scan(&gigaCount)
		if gigaCount > 0 {
			break
		}
		_, _ = db.Exec("UPDATE pens SET handsome_last_update_at = NULL WHERE tg_chat_id = ?", chatID)
	}

	sched := svc.NewSelectionScheduler(chatID)
	sched.next = &unhSelection
	sched.readyAt = time.Now().Add(-time.Minute)
	for range 5 {
		if sched.TryAutomatic(models.Message{ID: 12, Chat: models.Chat{ID: chatID}}, "/unh") {
			break
		}
		sched.next = &unhSelection
		sched.readyAt = time.Now().Add(-time.Minute)
		_, _ = db.Exec("UPDATE pens SET unhandsome_last_update_at = NULL WHERE tg_chat_id = ?", chatID)
	}

	// Simulate /forgetme for both users.
	_, _ = storage.ForgetGeminiUser(db, chatID, &models.User{ID: user1, FirstName: "alice"})
	_, _ = storage.ForgetGeminiUser(db, chatID, &models.User{ID: user2, FirstName: "bob"})

	// Check Telegram actually received the personal joke.
	mu.Lock()
	allSent := strings.Join(sentMsgs, "\n")
	mu.Unlock()
	if !strings.Contains(allSent, factMarker) {
		t.Fatalf("expected Telegram to receive personal joke with marker, got:\n%s", allSent)
	}

	// Check gemini_memories NEVER contains factMarker, yet DOES contain depersonalized game outcome and telegram_message_id.
	memCtx, err := storage.LoadGeminiMemoryContext(db, chatID, 50, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatalf("LoadGeminiMemoryContext: %v", err)
	}
	if strings.Contains(memCtx, factMarker) {
		t.Fatalf("personal joke leaked into gemini_memories after /forgetme:\n%s", memCtx)
	}
	if !strings.Contains(memCtx, "см") {
		t.Fatalf("depersonalized game outcome missing from gemini_memories:\n%s", memCtx)
	}
	var linkedMsgCount int
	if err := db.QueryRow("SELECT COUNT(*) FROM gemini_memories WHERE chat_id = ? AND telegram_message_id IS NOT NULL", chatID).Scan(&linkedMsgCount); err != nil || linkedMsgCount == 0 {
		t.Fatalf("expected telegram_message_id to be recorded for reactions, got %d (err=%v)", linkedMsgCount, err)
	}

	// Check logs NEVER leaked factMarker.
	if strings.Contains(logBuf.String(), factMarker) {
		t.Fatalf("personal joke leaked into logs:\n%s", logBuf.String())
	}

	// 3. Normal shared joke on /pen (after user2's personal cache was wiped by /forgetme) MUST still be saved into gemini_memories!
	svc.HandleSpin(models.Update{Message: &models.Message{
		ID:   13,
		Chat: models.Chat{ID: chatID},
		From: &models.User{ID: user2, Username: "bob"},
	}})
	memAfterShared, err := storage.LoadGeminiMemoryContext(db, chatID, 50, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatalf("LoadGeminiMemoryContext after shared: %v", err)
	}
	if !strings.Contains(memAfterShared, sharedText) {
		t.Fatalf("shared game result memory was broken, got:\n%s", memAfterShared)
	}
}

func TestRegisterMember_FiresOnUserRegisteredAcrossAllEntryPaths(t *testing.T) {
	t.Chdir(t.TempDir())
	db, err := storage.InitDB()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	const chatID = int64(-6020)
	svc := NewService(db, nil, time.Millisecond)

	var (
		mu         sync.Mutex
		registered []int64
	)
	svc.SetOnUserRegistered(func(cID, uID int64) {
		if cID != chatID {
			t.Errorf("unexpected chatID %d", cID)
		}
		mu.Lock()
		registered = append(registered, uID)
		mu.Unlock()
	})

	// 1. /pen (HandleSpin)
	svc.HandleSpin(models.Update{Message: &models.Message{
		ID:   1,
		Chat: models.Chat{ID: chatID},
		From: &models.User{ID: 101, Username: "pen_user"},
	}})
	// Repeat /pen for already-registered user must NOT fire again.
	svc.HandleSpin(models.Update{Message: &models.Message{
		ID:   2,
		Chat: models.Chat{ID: chatID},
		From: &models.User{ID: 101, Username: "pen_user"},
	}})

	// 2. /giga (ChooseGiga — holds svc.mu while calling registerMember -> must not deadlock!)
	svc.ChooseGiga(models.Update{Message: &models.Message{
		ID:   3,
		Chat: models.Chat{ID: chatID},
		From: &models.User{ID: 102, Username: "giga_user"},
	}})

	// 3. /unh (ChooseUnhandsome — also holds svc.mu)
	svc.ChooseUnhandsome(models.Update{Message: &models.Message{
		ID:   4,
		Chat: models.Chat{ID: chatID},
		From: &models.User{ID: 103, Username: "unh_user"},
	}})

	// 4. Regular message (EnsureRegistered)
	svc.EnsureRegistered(models.Update{Message: &models.Message{
		ID:   5,
		Chat: models.Chat{ID: chatID},
		From: &models.User{ID: 104, Username: "msg_user"},
	}})
	// Repeat message for existing user must NOT fire again.
	svc.EnsureRegistered(models.Update{Message: &models.Message{
		ID:   6,
		Chat: models.Chat{ID: chatID},
		From: &models.User{ID: 104, Username: "msg_user"},
	}})

	mu.Lock()
	defer mu.Unlock()
	want := []int64{101, 102, 103, 104}
	if len(registered) != len(want) {
		t.Fatalf("registered = %v, want %v", registered, want)
	}
	for i := range want {
		if registered[i] != want[i] {
			t.Fatalf("registered[%d] = %d, want %d (full=%v)", i, registered[i], want[i], registered)
		}
	}
}

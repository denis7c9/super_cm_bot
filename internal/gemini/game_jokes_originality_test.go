package gemini

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/reminder"
	"github.com/denis1011101/super_cm_bot/internal/storage"
	"github.com/go-telegram/bot/models"
)

func TestGameJokeOriginality_FiltersStyleCopiesAndCosmeticVariants(t *testing.T) {
	// Every prompt example and its cosmetic variants must be dropped.
	cosmetic := []string{
		"ЭТО УЖЕ ЛУЧШЕ ЧЕМ ЕДИНИЦА",
		"На повышение идешь?",
		"это rampage ауф волчара!!!",
		"Не переживай, до свадьбы отрастет!",
		"ЧЕЕЕЕЛ... вобще ничего не сдвинулось",
		"вас перепутали в роддоме",
		"Обмен без возврата, держи крепче 🤝",
		"А вот и наш волчара альфа самец",
		"Расследование завершено голубчик попался",
	}
	for _, example := range gameJokeStyleExamples {
		if !isGameJokeStyleCopy(example) {
			t.Errorf("exact style example was not rejected: %q", example)
		}
	}
	for _, variant := range cosmetic {
		if !isGameJokeStyleCopy(variant) {
			t.Errorf("cosmetic style-example variant was not rejected: %q", variant)
		}
	}

	// Prompt explicitly forbids copying examples and separates outcomes.
	sys, usr := buildGameJokePrompts(GameJokePromptInput{
		IsPersonal: true,
		Now:        time.Date(2026, time.December, 30, 10, 0, 0, 0, reminder.Location()),
	})
	for _, want := range []string{
		"tone reference ONLY",
		"forbidden",
		"NEVER consolation, loss, shrinking",
		"never claim growth",
		"pen_add_small",
		"pen_add_big",
		"pen_diff_small",
		"pen_diff_big",
		"pen_zero",
		"pen_reset",
		"pen_swap",
	} {
		if !strings.Contains(sys, want) {
			t.Errorf("system prompt missing %q", want)
		}
	}
	if !strings.Contains(usr, "Необязательные темы для разнообразия") {
		t.Errorf("user prompt missing theme hints:\n%s", usr)
	}

	// A batch with copies + contradictions still keeps all valid lines without losing the batch.
	raw := `{
		"pen_add_small": [
			"не переживай, до свадьбы отрастёт",
			"НЕ ПЕРЕЖИВАЙ, ДО СВАДЬБЫ ОТРАСТЕТ!!!",
			"Маленький шаг вверх, зато бодро!",
			"Тихонько ползём в правильную сторону ✨"
		],
		"pen_swap": [
			"Обмен без возврата 🤝",
			"Теперь у вас одна биография на двоих 🃏"
		],
		"pen_zero": [
			"Чеееел... вообще ничего не сдвинулось.",
			"Полный штиль на радаре 🧘"
		]
	}`
	parsed, err := parseAndValidateGameJokes(raw)
	if err != nil {
		t.Fatalf("batch should not fail due to a few bad lines: %v", err)
	}
	if len(parsed[storage.GameJokePenAddSmall]) != 2 {
		t.Fatalf("pen_add_small = %v, want 2 kept valid lines", parsed[storage.GameJokePenAddSmall])
	}
	if len(parsed[storage.GameJokePenSwap]) != 1 || parsed[storage.GameJokePenSwap][0] != "Теперь у вас одна биография на двоих 🃏" {
		t.Fatalf("pen_swap = %v", parsed[storage.GameJokePenSwap])
	}
	if len(parsed[storage.GameJokePenZero]) != 1 || parsed[storage.GameJokePenZero][0] != "Полный штиль на радаре 🧘" {
		t.Fatalf("pen_zero = %v", parsed[storage.GameJokePenZero])
	}
}

func TestGameJokeCategorySemantics_RejectsObviousContradictions(t *testing.T) {
	contradictions := []struct {
		cat  string
		text string
	}{
		{storage.GameJokePenAddSmall, "Не переживай, до свадьбы отрастёт"},
		{storage.GameJokePenAddSmall, "Да ладно, до свадьбы отрастёт"},
		{storage.GameJokePenAddSmall, "Обидная потеря на ровном месте"},
		{storage.GameJokePenAddBig, "Внезапно усох прямо на глазах"},
		{storage.GameJokeGiga, "Жаль, конечно, сильно сдулся"},
		{storage.GameJokePenDiffSmall, "Хороший прирост, так держать"},
		{storage.GameJokePenDiffBig, "Ого, вырос как на дрожжах"},
		{storage.GameJokePenReset, "Отлично прибавил к результату"},
		{storage.GameJokeUnh, "Красавчик, заметно подрос"},
		{storage.GameJokePenZero, "Наконец-то вырос хоть немного"},
		{storage.GameJokePenZero, "Обидная потеря за сегодня"},
		{storage.GameJokePenSwap, "Опять подрос на ровном месте"},
		{storage.GameJokePenSwap, "Неожиданно сдулся перед финишем"},
	}
	for _, tc := range contradictions {
		if !gameJokeContradictsCategory(tc.cat, tc.text) {
			t.Errorf("expected contradiction for %s: %q", tc.cat, tc.text)
		}
	}

	valid := []struct {
		cat  string
		text string
	}{
		{storage.GameJokePenAddSmall, "Скромный прирост, но вектор радует"},
		{storage.GameJokePenAddBig, "Мощный рывок прямо в космос"},
		{storage.GameJokePenDiffSmall, "Лёгкий сдвиг назад, не драма"},
		{storage.GameJokePenDiffBig, "Да ладно, до свадьбы вырастет"},
		{storage.GameJokePenZero, "Полный штиль на табло"},
		{storage.GameJokePenReset, "Чистый лист и новая попытка"},
		{storage.GameJokePenSwap, "Смена декораций и чужая судьба"},
		{storage.GameJokeGiga, "Корона сегодня точно твоя"},
		{storage.GameJokeUnh, "Удача явно взяла выходной"},
	}
	for _, tc := range valid {
		if gameJokeContradictsCategory(tc.cat, tc.text) {
			t.Errorf("unexpected contradiction for %s: %q", tc.cat, tc.text)
		}
	}
}

func TestGameJokeRefresher_CrossSetDedupWithoutExtraRequests(t *testing.T) {
	db := setupGeminiDB(t)
	now := time.Date(2026, time.December, 30, 10, 0, 0, 0, reminder.Location())
	const chatID = int64(-7100)
	if _, err := db.Exec(`INSERT INTO pens (tg_pen_id, tg_chat_id, pen_name, pen_length, is_active) VALUES (1, ?, 'denis', 20, TRUE)`, chatID); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		isShared := strings.Contains(string(body), "общий набор")
		resp := map[string][]string{
			storage.GameJokePenAddSmall: {
				"Общая шутка для проверки дублей!",
				"Вторая шутка дня на удачу ✨",
			},
		}
		if !isShared {
			// 1 cosmetic duplicate of shared + 1 unique personal phrase.
			resp = map[string][]string{
				storage.GameJokePenAddSmall: {
					"общая шутка для проверки дублей",
					"Уникальная личная реплика Дениса 🔥",
				},
			}
		}
		payload, _ := json.Marshal(resp)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{map[string]any{"finishReason": "STOP", "content": map[string]any{"parts": []any{map[string]any{"text": string(payload)}}}}},
		})
	}))
	defer server.Close()

	agent := NewAgentWithConfig(Config{
		DB:         db,
		Client:     server.Client(),
		APIKey:     "test-key",
		APIBaseURL: server.URL,
		Model:      "gemini-4-hydrogen",
	})
	refresher := NewGameJokeRefresher(GameJokeRefresherConfig{
		DB:             db,
		ChatID:         chatID,
		Generator:      agent,
		Now:            func() time.Time { return now },
		NoStartupDelay: true,
		NoInterDelay:   true,
	})

	stats := refresher.RefreshMissingForDay(context.Background(), now)
	if !stats.SharedGenerated || stats.PlayersGenerated != 1 {
		t.Fatalf("stats = %+v", stats)
	}
	if calls.Load() != 2 {
		t.Fatalf("cross-set dedup must not trigger extra requests, got %d calls", calls.Load())
	}
	if c, err := storage.CountGameJokes(db, chatID, 0); err != nil || c != 2 {
		t.Fatalf("shared count = %d (err=%v), want 2", c, err)
	}
	if c, err := storage.CountGameJokes(db, chatID, 1); err != nil || c != 1 {
		t.Fatalf("personal count = %d (err=%v), want 1 (duplicate dropped)", c, err)
	}
}

func TestGameJokeRefresher_NewPlayerBackgroundRefill(t *testing.T) {
	loc := reminder.Location()
	now := time.Date(2026, time.December, 30, 1, 46, 0, 0, loc)
	const (
		targetChat = int64(-7200)
		otherChat  = int64(-7201)
	)

	t.Run("refills_only_new_player_after_daily_pass_and_ignores_duplicates_and_other_chats", func(t *testing.T) {
		db := setupGeminiDB(t)
		_, _ = db.Exec(`INSERT INTO pens (tg_pen_id, tg_chat_id, pen_name, pen_length, is_active) VALUES (1, ?, 'bot1', 10, TRUE), (2, ?, 'bot2', 12, TRUE)`, targetChat, targetChat)

		var (
			mu    sync.Mutex
			calls []string
		)
		gate := make(chan struct{})
		enteredNew := make(chan struct{}, 1)
		gen := &blockingMockJokeGen{
			onPersonal: func(_ context.Context, input GameJokePromptInput) {
				mu.Lock()
				calls = append(calls, input.DisplayName)
				mu.Unlock()
				if input.DisplayName == "live_player" {
					select {
					case enteredNew <- struct{}{}:
					default:
					}
					<-gate
				}
			},
		}

		refresher := NewGameJokeRefresher(GameJokeRefresherConfig{
			DB:             db,
			ChatID:         targetChat,
			Generator:      gen,
			Now:            func() time.Time { return now },
			NoStartupDelay: true,
			NoInterDelay:   true,
		})

		// Daily pass at 01:46 populates shared + 2 existing players.
		stats := refresher.RefreshMissingForDay(context.Background(), now)
		if !stats.SharedGenerated || stats.PlayersGenerated != 2 {
			t.Fatalf("daily pass stats = %+v", stats)
		}

		// Live player registers at 01:47 in targetChat (plus duplicate call & non-target chat).
		_, _ = db.Exec(`INSERT INTO pens (tg_pen_id, tg_chat_id, pen_name, pen_length, is_active) VALUES (99, ?, 'live_player', 5, TRUE)`, targetChat)
		_, _ = db.Exec(`INSERT INTO pens (tg_pen_id, tg_chat_id, pen_name, pen_length, is_active) VALUES (88, ?, 'stranger', 5, TRUE)`, otherChat)

		// NotifyNewPlayer MUST return immediately without blocking on gate.
		refresher.NotifyNewPlayer(otherChat, 88)
		refresher.NotifyNewPlayer(targetChat, 99)
		refresher.NotifyNewPlayer(targetChat, 99) // duplicate burst
		<-enteredNew
		close(gate)

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if c, err := storage.CountGameJokes(db, targetChat, 99); err == nil && c == 1 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if c, err := storage.CountGameJokes(db, targetChat, 99); err != nil || c != 1 {
			t.Fatalf("new player jokes = %d (err=%v), want 1", c, err)
		}
		// Existing players must NOT have been regenerated; stranger must NOT have been generated.
		mu.Lock()
		got := append([]string(nil), calls...)
		mu.Unlock()
		if len(got) != 3 || got[2] != "live_player" {
			t.Fatalf("personal generation calls = %v, want [bot1 bot2 live_player]", got)
		}
		// Calling again for already-attempted player 99 on same day is a no-op.
		skipStats := refresher.RefreshNewPlayer(context.Background(), now.Add(time.Minute), 99)
		if skipStats.PlayersSkipped != 1 || skipStats.PlayersGenerated != 0 {
			t.Fatalf("repeat new-player refill should skip, got %+v", skipStats)
		}
	})

	t.Run("respects_before_pass_daily_cap_429_pause_forgetme_and_no_key", func(t *testing.T) {
		// 1. Before today's shared pass runs -> does nothing.
		db1 := setupGeminiDB(t)
		_, _ = db1.Exec(`INSERT INTO pens (tg_pen_id, tg_chat_id, pen_name, pen_length, is_active) VALUES (1, ?, 'early', 5, TRUE)`, targetChat)
		var earlyCalls atomic.Int32
		r1 := NewGameJokeRefresher(GameJokeRefresherConfig{
			DB:     db1,
			ChatID: targetChat,
			Generator: &blockingMockJokeGen{onPersonal: func(_ context.Context, _ GameJokePromptInput) {
				earlyCalls.Add(1)
			}},
			Now:            func() time.Time { return now },
			NoStartupDelay: true,
			NoInterDelay:   true,
		})
		_ = r1.RefreshNewPlayer(context.Background(), now, 1)
		if earlyCalls.Load() != 0 {
			t.Fatalf("must not generate before today's daily pass started, got %d", earlyCalls.Load())
		}

		// 2. Daily cap reached (20 players attempted today) -> skipped.
		db2 := setupGeminiDB(t)
		dayKey := now.Format("2006-01-02")
		_ = storage.MarkGameJokeAttemptDay(db2, targetChat, 0, dayKey, now)
		for id := int64(1); id <= 20; id++ {
			_ = storage.MarkGameJokeAttemptDay(db2, targetChat, id, dayKey, now)
		}
		_, _ = db2.Exec(`INSERT INTO pens (tg_pen_id, tg_chat_id, pen_name, pen_length, is_active) VALUES (21, ?, 'twentyfirst', 5, TRUE)`, targetChat)
		var capCalls atomic.Int32
		r2 := NewGameJokeRefresher(GameJokeRefresherConfig{
			DB:     db2,
			ChatID: targetChat,
			Generator: &blockingMockJokeGen{onPersonal: func(_ context.Context, _ GameJokePromptInput) {
				capCalls.Add(1)
			}},
			Now:              func() time.Time { return now },
			MaxPlayersPerRun: 20,
			NoStartupDelay:   true,
			NoInterDelay:     true,
		})
		_ = r2.RefreshNewPlayer(context.Background(), now, 21)
		if capCalls.Load() != 0 {
			t.Fatalf("new player bypassed daily cap of 20, got %d calls", capCalls.Load())
		}

		// 3. Active 429 pause -> skipped.
		db3 := setupGeminiDB(t)
		_ = storage.MarkGameJokeAttemptDay(db3, targetChat, 0, dayKey, now)
		_ = storage.SetGameJokeQuotaBlockedUntil(db3, targetChat, now.Add(5*time.Minute), now)
		_, _ = db3.Exec(`INSERT INTO pens (tg_pen_id, tg_chat_id, pen_name, pen_length, is_active) VALUES (1, ?, 'paused', 5, TRUE)`, targetChat)
		var pauseCalls atomic.Int32
		r3 := NewGameJokeRefresher(GameJokeRefresherConfig{
			DB:     db3,
			ChatID: targetChat,
			Generator: &blockingMockJokeGen{onPersonal: func(_ context.Context, _ GameJokePromptInput) {
				pauseCalls.Add(1)
			}},
			Now:            func() time.Time { return now },
			NoStartupDelay: true,
			NoInterDelay:   true,
		})
		stPause := r3.RefreshNewPlayer(context.Background(), now, 1)
		if !stPause.StoppedOnQuota || pauseCalls.Load() != 0 {
			t.Fatalf("new player ignored active 429 pause: stats=%+v calls=%d", stPause, pauseCalls.Load())
		}

		// 4. /forgetme mid-flight discards stale batch.
		db4 := setupGeminiDB(t)
		_ = storage.MarkGameJokeAttemptDay(db4, targetChat, 0, dayKey, now)
		_, _ = db4.Exec(`INSERT INTO pens (tg_pen_id, tg_chat_id, pen_name, pen_length, is_active) VALUES (42, ?, 'forgetme', 5, TRUE)`, targetChat)
		r4 := NewGameJokeRefresher(GameJokeRefresherConfig{
			DB:     db4,
			ChatID: targetChat,
			Generator: &blockingMockJokeGen{onPersonal: func(_ context.Context, _ GameJokePromptInput) {
				_, _ = storage.ForgetGeminiUser(db4, targetChat, &models.User{ID: 42, FirstName: "forgetme"})
			}},
			Now:            func() time.Time { return now },
			NoStartupDelay: true,
			NoInterDelay:   true,
		})
		stForget := r4.RefreshNewPlayer(context.Background(), now, 42)
		if stForget.PlayersDiscarded != 1 || stForget.PlayersGenerated != 0 {
			t.Fatalf("expected discarded stale batch on /forgetme, got %+v", stForget)
		}
		if c, err := storage.CountGameJokes(db4, targetChat, 42); err != nil || c != 0 {
			t.Fatalf("stale jokes leaked after /forgetme: count=%d err=%v", c, err)
		}

		// 5. No API key -> no-op.
		r5 := NewGameJokeRefresher(GameJokeRefresherConfig{
			DB:             db4,
			ChatID:         targetChat,
			Generator:      NewAgentWithConfig(Config{DB: db4, APIKey: ""}),
			Now:            func() time.Time { return now },
			NoStartupDelay: true,
			NoInterDelay:   true,
		})
		stNoKey := r5.RefreshNewPlayer(context.Background(), now, 43)
		if stNoKey.PlayersGenerated != 0 || stNoKey.PlayersFailed != 0 {
			t.Fatalf("expected no-op without key, got %+v", stNoKey)
		}
	})
}

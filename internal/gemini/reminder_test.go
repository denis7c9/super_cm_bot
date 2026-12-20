package gemini

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/reminder"
	"github.com/denis1011101/super_cm_bot/internal/storage"
	"github.com/denis1011101/super_cm_bot/internal/testutil"
	"github.com/go-telegram/bot/models"
)

func yekatTime(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.ParseInLocation("2006-01-02 15:04", value, reminder.Location())
	if err != nil {
		t.Fatalf("parse yekatTime %q: %v", value, err)
	}
	return parsed
}

// TestRecordCommandMemory — команда пишется от имени автора, чтобы ответ бота
// в контексте не висел без адресата.
func TestRecordCommandMemory(t *testing.T) {
	db := setupGeminiDB(t)
	chatID := int64(-987654321)

	RecordCommandMemory(db, chatID, &models.User{ID: 42, FirstName: "Enroscado"}, "/myfacts")

	memCtx, err := storage.LoadGeminiMemoryContext(db, chatID, 10, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatalf("LoadGeminiMemoryContext: %v", err)
	}
	if memCtx != "Enroscado: /myfacts" {
		t.Fatalf("Expected command in memory, got %q", memCtx)
	}
}

func TestGeminiAgentCreatesAndAsksTimeForReminders(t *testing.T) {
	db := setupGeminiDB(t)
	now := yekatTime(t, "2026-12-15 14:00")
	const chatID = int64(-100777)

	var (
		llmReply         string
		lastSystemPrompt string
	)
	llmServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			SystemInstruction struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"system_instruction"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err == nil && len(req.SystemInstruction.Parts) > 0 {
			lastSystemPrompt = req.SystemInstruction.Parts[0].Text
		}
		resp := map[string]any{
			"candidates": []any{
				map[string]any{
					"content": map[string]any{
						"parts": []any{map[string]any{"text": llmReply}},
					},
				},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer llmServer.Close()

	sentCh := make(chan string, 4)
	tgClient := &http.Client{Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot"}}`
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			sentCh <- r.FormValue("text")
			body = `{"ok":true,"result":{"message_id":99,"date":0,"chat":{"id":-100777,"type":"group"},"text":"ok"}}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	bot := testutil.NewMockTelegramBot(t, tgClient)

	agent := NewAgentWithConfig(Config{
		DB:          db,
		Bot:         bot,
		BotUsername: "super_cum_lovers_bot",
		APIKey:      "test-key",
		APIBaseURL:  llmServer.URL,
		Model:       "gemini-4-hydrogen",
		Now:         func() time.Time { return now },
		ResponseDelay: func() time.Duration {
			return 0
		},
	})

	// 1. Дата без времени -> бот спрашивает "Эй, во сколько напомнить?" и ничего не сохраняет.
	llmReply = "Записал [REMIND: 2026-12-20 | калик]"
	ok := agent.TryRespondImmediate(models.Message{
		ID:   10,
		Date: int(now.Unix()),
		Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		From: &models.User{ID: 7, Username: "denis", FirstName: "Denis"},
		Text: "@super_cum_lovers_bot напомни плиз калик 20 декабря",
	})
	if !ok {
		t.Fatal("TryRespondImmediate returned false")
	}
	select {
	case got := <-sentCh:
		if got != reminder.AskTimeText {
			t.Fatalf("reply = %q, want %q", got, reminder.AskTimeText)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ask-time reply")
	}
	if !strings.Contains(lastSystemPrompt, "Asia/Yekaterinburg") || !strings.Contains(lastSystemPrompt, reminder.AskTimeText) {
		t.Fatalf("system prompt missing reminder instructions: %q", lastSystemPrompt)
	}
	if pending, err := reminder.ListPending(db, chatID); err != nil || len(pending) != 0 {
		t.Fatalf("expected 0 reminders when time missing, got %d (err=%v)", len(pending), err)
	}

	// 2. Дата и время -> сохраняется за 6 часов и подтверждается с точным временем Екб.
	llmReply = "Записал! 😉 [REMIND: 2026-12-20 20:00 | калик]"
	ok = agent.TryRespondImmediate(models.Message{
		ID:   11,
		Date: int(now.Unix()),
		Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		From: &models.User{ID: 7, Username: "denis", FirstName: "Denis"},
		Text: "@super_cum_lovers_bot напомни плиз калик 20 декабря в 20:00",
	})
	if !ok {
		t.Fatal("TryRespondImmediate returned false")
	}
	select {
	case got := <-sentCh:
		want := "Записал! 😉\n⏰ Напомню 20.12 в 14:00 Екб (событие в 20:00)"
		if got != want {
			t.Fatalf("reply = %q, want %q", got, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for confirmation reply")
	}

	pending, err := reminder.ListPending(db, chatID)
	if err != nil || len(pending) != 1 {
		t.Fatalf("expected 1 saved reminder, got %d (err=%v)", len(pending), err)
	}
	if pending[0].UserMention != "@denis" || pending[0].Text != "калик" {
		t.Fatalf("unexpected reminder row: %+v", pending[0])
	}
	if !pending[0].RemindAt.Equal(yekatTime(t, "2026-12-20 14:00")) {
		t.Fatalf("RemindAt = %s, want 2026-12-20 14:00 +05", pending[0].RemindAt)
	}
}

func TestGeminiAgentReminderScreenshotCase503AndGarbageReply(t *testing.T) {
	now := yekatTime(t, "2026-12-15 23:05")
	const chatID = int64(-100778)

	for _, tc := range []struct {
		name     string
		apiKey   string
		llmReply string
		llmCode  int
	}{
		{name: "http_503", apiKey: "test-key", llmCode: http.StatusServiceUnavailable},
		{name: "garbage_reply_without_tag", apiKey: "test-key", llmCode: http.StatusOK, llmReply: "У"},
		{name: "without_api_key", apiKey: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupGeminiDB(t)
			var llmCalls atomic.Int32
			llmServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				llmCalls.Add(1)
				if tc.llmCode != http.StatusOK {
					w.WriteHeader(tc.llmCode)
					_, _ = w.Write([]byte(`{"error":{"code":503,"message":"unavailable"}}`))
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"candidates": []any{
						map[string]any{"content": map[string]any{"parts": []any{map[string]any{"text": tc.llmReply}}}},
					},
				})
			}))
			defer llmServer.Close()

			sentCh := make(chan string, 4)
			tgClient := &http.Client{Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
				body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot"}}`
				if strings.HasSuffix(r.URL.Path, "/sendMessage") {
					sentCh <- r.FormValue("text")
					body = `{"ok":true,"result":{"message_id":101,"date":0,"chat":{"id":-100778,"type":"group"},"text":"ok"}}`
				}
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
			})}
			bot := testutil.NewMockTelegramBot(t, tgClient)

			agent := NewAgentWithConfig(Config{
				DB:            db,
				Bot:           bot,
				BotUsername:   "super_cum_lovers_bot",
				APIKey:        tc.apiKey,
				APIBaseURL:    llmServer.URL,
				Model:         "gemini-4-hydrogen",
				Now:           func() time.Time { return now },
				ResponseDelay: func() time.Duration { return 0 },
				MaxAttempts:   1,
			})

			ok := agent.TryRespondImmediate(models.Message{
				ID:   1,
				Date: int(now.Unix()),
				Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
				From: &models.User{ID: 7, Username: "denis", FirstName: "Denis"},
				Text: "@super_cum_lovers_bot напомни в 23.20 про калик плиз",
			})
			if !ok {
				t.Fatal("TryRespondImmediate returned false")
			}

			select {
			case got := <-sentCh:
				want := "⏰ Напомню 15.12 в 23:20 (Екб)"
				if got != want {
					t.Fatalf("reply = %q, want %q", got, want)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("timed out waiting for confirmation reply")
			}

			pending, err := reminder.ListPending(db, chatID)
			if err != nil || len(pending) != 1 {
				t.Fatalf("expected exactly 1 saved reminder, got %d (err=%v)", len(pending), err)
			}
			if pending[0].Text != "калик" || !pending[0].RemindAt.Equal(yekatTime(t, "2026-12-15 23:20")) {
				t.Fatalf("unexpected reminder row: %+v", pending[0])
			}
			if llmCalls.Load() != 0 {
				t.Fatalf("expected unambiguous local reminder not to depend on Gemini, got %d LLM calls", llmCalls.Load())
			}
		})
	}
}

func TestGeminiAgentComplexReminderWithoutValidTagClarifiesInsteadOfPromising(t *testing.T) {
	db := setupGeminiDB(t)
	now := yekatTime(t, "2026-12-15 23:05")
	const chatID = int64(-100779)

	llmServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{
				map[string]any{"content": map[string]any{"parts": []any{map[string]any{"text": "У"}}}},
			},
		})
	}))
	defer llmServer.Close()

	sentCh := make(chan string, 2)
	tgClient := &http.Client{Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot"}}`
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			sentCh <- r.FormValue("text")
			body = `{"ok":true,"result":{"message_id":102,"date":0,"chat":{"id":-100779,"type":"group"},"text":"ok"}}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	bot := testutil.NewMockTelegramBot(t, tgClient)

	agent := NewAgentWithConfig(Config{
		DB:            db,
		Bot:           bot,
		BotUsername:   "super_cum_lovers_bot",
		APIKey:        "test-key",
		APIBaseURL:    llmServer.URL,
		Model:         "gemini-4-hydrogen",
		Now:           func() time.Time { return now },
		ResponseDelay: func() time.Duration { return 0 },
	})

	agent.TryRespondImmediate(models.Message{
		ID:   1,
		Date: int(now.Unix()),
		Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		From: &models.User{ID: 7, Username: "denis", FirstName: "Denis"},
		Text: "@super_cum_lovers_bot напомни в пятницу про калик",
	})

	select {
	case got := <-sentCh:
		if got != reminder.UnclearReminderText {
			t.Fatalf("reply = %q, want clarification %q", got, reminder.UnclearReminderText)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for clarification reply")
	}

	if pending, err := reminder.ListPending(db, chatID); err != nil || len(pending) != 0 {
		t.Fatalf("expected 0 reminders when Gemini omitted tag, got %d (err=%v)", len(pending), err)
	}
}

func TestGeminiAgentDoesNotConfirmWhenSaveFails(t *testing.T) {
	db := setupGeminiDB(t)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	now := yekatTime(t, "2026-12-15 23:05")
	const chatID = int64(-100780)

	sentCh := make(chan string, 2)
	tgClient := &http.Client{Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot"}}`
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			sentCh <- r.FormValue("text")
			body = `{"ok":true,"result":{"message_id":103,"date":0,"chat":{"id":-100780,"type":"group"},"text":"ok"}}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	bot := testutil.NewMockTelegramBot(t, tgClient)

	agent := NewAgentWithConfig(Config{
		DB:          db,
		Bot:         bot,
		BotUsername: "super_cum_lovers_bot",
		Now:         func() time.Time { return now },
	})

	agent.TryRespondImmediate(models.Message{
		ID:   1,
		Date: int(now.Unix()),
		Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		From: &models.User{ID: 7, Username: "denis", FirstName: "Denis"},
		Text: "@super_cum_lovers_bot напомни в 23.20 про калик плиз",
	})

	select {
	case got := <-sentCh:
		if strings.Contains(got, "Напомню") {
			t.Fatalf("must not confirm reminder when DB save fails, got %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for error reply")
	}
}

func TestGenerateReminderPhrase_StripsTagsAndDoesNotRunCommandsOrSaveFacts(t *testing.T) {
	db := setupGeminiDB(t)
	now := yekatTime(t, "2026-12-15 23:20")
	const chatID = int64(-100781)

	llmServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{
				map[string]any{
					"content": map[string]any{
						"parts": []any{map[string]any{
							"text": "Пора раскуривать угли! 🔥 [CMD: /giga] [SAVE: Denis — обожает калик]",
						}},
					},
				},
			},
		})
	}))
	defer llmServer.Close()

	var cmdCalled atomic.Bool
	agent := NewAgentWithConfig(Config{
		DB:         db,
		APIKey:     "test-key",
		APIBaseURL: llmServer.URL,
		Model:      "gemini-4-hydrogen",
		Now:        func() time.Time { return now },
		AutoCommandHandler: func(models.Message, string) bool {
			cmdCalled.Store(true)
			return true
		},
	})

	rem := reminder.Reminder{
		ID:          1,
		ChatID:      chatID,
		UserID:      7,
		UserMention: "@denis",
		Text:        "калик",
		EventAt:     now,
		RemindAt:    now,
	}

	got := reminder.BuildNotification(context.Background(), rem, now, agent.GenerateReminderPhrase)
	want := "⏰ @denis, напоминаю: калик\nПора раскуривать угли! 🔥"
	if got != want {
		t.Fatalf("notification = %q, want %q", got, want)
	}
	if cmdCalled.Load() {
		t.Fatal("GenerateReminderPhrase must never trigger auto commands")
	}
	facts, err := storage.LoadRandomGeminiUserFacts(db, chatID, 10)
	if err != nil || len(facts) != 0 {
		t.Fatalf("GenerateReminderPhrase must never save facts, got %+v (err=%v)", facts, err)
	}

	// Без API ключа сразу фоллбек на обычный FormatNotification.
	noKeyAgent := NewAgentWithConfig(Config{DB: db, APIKey: ""})
	fallback := reminder.BuildNotification(context.Background(), rem, now, noKeyAgent.GenerateReminderPhrase)
	if fallback != "⏰ @denis, напоминаю: калик" {
		t.Fatalf("no-key fallback = %q", fallback)
	}
}

func TestGeminiAgentMultiTurnClarificationWithoutAPIKey(t *testing.T) {
	db := setupGeminiDB(t)
	now := yekatTime(t, "2026-12-15 10:00")
	const chatID = int64(-100782)

	sentCh := make(chan string, 4)
	tgClient := &http.Client{Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot"}}`
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			sentCh <- r.FormValue("text")
			body = `{"ok":true,"result":{"message_id":105,"date":0,"chat":{"id":-100782,"type":"group"},"text":"ok"}}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	bot := testutil.NewMockTelegramBot(t, tgClient)

	agent := NewAgentWithConfig(Config{
		DB:          db,
		Bot:         bot,
		BotUsername: "super_cum_lovers_bot",
		APIKey:      "",
		Now:         func() time.Time { return now },
	})

	// Шаг 1: "Напомни завтра про встречу" -> бот уточняет время без Gemini.
	agent.TryRespondImmediate(models.Message{
		ID:   1,
		Date: int(now.Unix()),
		Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		From: &models.User{ID: 7, Username: "denis", FirstName: "Denis"},
		Text: "@super_cum_lovers_bot Напомни завтра про встречу",
	})
	select {
	case got := <-sentCh:
		if got != reminder.AskTimeText {
			t.Fatalf("turn 1 reply = %q, want %q", got, reminder.AskTimeText)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for turn 1 clarification")
	}

	// Шаг 2: "В 14:00" -> сохраняет напоминание на завтра 14:00 без API-ключа.
	agent.TryRespondImmediate(models.Message{
		ID:   2,
		Date: int(now.Unix()),
		Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		From: &models.User{ID: 7, Username: "denis", FirstName: "Denis"},
		Text: "В 14:00",
	})
	select {
	case got := <-sentCh:
		want := "⏰ Напомню 16.12 в 14:00 (Екб)"
		if got != want {
			t.Fatalf("turn 2 reply = %q, want %q", got, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for turn 2 confirmation")
	}

	pending, err := reminder.ListPending(db, chatID)
	if err != nil || len(pending) != 1 {
		t.Fatalf("expected 1 saved reminder, got %d (err=%v)", len(pending), err)
	}
	if pending[0].Text != "встречу" || !pending[0].RemindAt.Equal(yekatTime(t, "2026-12-16 14:00")) {
		t.Fatalf("unexpected saved reminder: %+v", pending[0])
	}
}

func TestGeminiAgentPendingDraftCancelAndNormalChatFallback(t *testing.T) {
	db := setupGeminiDB(t)
	now := yekatTime(t, "2026-12-15 10:00")
	const chatID = int64(-100783)

	var llmCalls atomic.Int32
	llmServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		llmCalls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{
				map[string]any{"content": map[string]any{"parts": []any{map[string]any{"text": "Да всё норм!"}}}},
			},
		})
	}))
	defer llmServer.Close()

	sentCh := make(chan string, 6)
	tgClient := &http.Client{Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot"}}`
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			sentCh <- r.FormValue("text")
			body = `{"ok":true,"result":{"message_id":120,"date":0,"chat":{"id":-100783,"type":"group"},"text":"ok"}}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	bot := testutil.NewMockTelegramBot(t, tgClient)

	agent := NewAgentWithConfig(Config{
		DB:            db,
		Bot:           bot,
		BotUsername:   "super_cum_lovers_bot",
		APIKey:        "test-key",
		APIBaseURL:    llmServer.URL,
		Model:         "gemini-4-hydrogen",
		Now:           func() time.Time { return now },
		ResponseDelay: func() time.Duration { return 0 },
	})

	// 1. "Напомни в 15:00" -> бот спрашивает "Эй, о чём напомнить?".
	agent.TryRespondImmediate(models.Message{
		ID: 1, Date: int(now.Unix()), Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		From: &models.User{ID: 7, Username: "denis", FirstName: "Denis"},
		Text: "@super_cum_lovers_bot Напомни в 15:00",
	})
	if got := <-sentCh; got != reminder.AskTextText {
		t.Fatalf("turn 1 = %q, want %q", got, reminder.AskTextText)
	}

	// 2. "Отмена" -> отменяет без вызова Gemini и ничего не сохраняет.
	agent.TryRespondImmediate(models.Message{
		ID: 2, Date: int(now.Unix()), Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		From: &models.User{ID: 7, Username: "denis", FirstName: "Denis"},
		Text: "Отмена",
	})
	if got := <-sentCh; got != reminder.CancelledReminderText {
		t.Fatalf("turn 2 = %q, want %q", got, reminder.CancelledReminderText)
	}
	if llmCalls.Load() != 0 {
		t.Fatalf("expected 0 LLM calls on cancel, got %d", llmCalls.Load())
	}

	// 3. Снова "Напомни в 15:00", затем "@bot как дела?" -> идёт в обычный диалог Gemini, напоминание не создаётся.
	agent.TryRespondImmediate(models.Message{
		ID: 3, Date: int(now.Unix()), Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		From: &models.User{ID: 7, Username: "denis", FirstName: "Denis"},
		Text: "@super_cum_lovers_bot Напомни в 15:00",
	})
	if got := <-sentCh; got != reminder.AskTextText {
		t.Fatalf("turn 3 = %q, want %q", got, reminder.AskTextText)
	}

	agent.TryRespondImmediate(models.Message{
		ID: 4, Date: int(now.Unix()), Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		From: &models.User{ID: 7, Username: "denis", FirstName: "Denis"},
		Text: "@super_cum_lovers_bot как дела?",
	})
	if got := <-sentCh; got != "Да всё норм!" {
		t.Fatalf("turn 4 = %q, want Gemini chat reply", got)
	}
	if llmCalls.Load() != 1 {
		t.Fatalf("expected 1 LLM call for '@bot как дела?', got %d", llmCalls.Load())
	}
	if pending, err := reminder.ListPending(db, chatID); err != nil || len(pending) != 0 {
		t.Fatalf("expected 0 reminders, got %+v (err=%v)", pending, err)
	}
}

func TestGeminiAgentConcurrentFollowUpsCreateSingleReminder(t *testing.T) {
	db := setupGeminiDB(t)
	now := yekatTime(t, "2026-12-15 10:00")
	const chatID = int64(-100784)

	askCh := make(chan string, 1)
	firstConfirmEntered := make(chan struct{})
	releaseFirstConfirm := make(chan struct{})
	confirmCh := make(chan string, 4)
	var confirmCount atomic.Int32

	tgClient := &http.Client{Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot"}}`
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			text := r.FormValue("text")
			if text == reminder.AskTimeText {
				askCh <- text
			} else if strings.HasPrefix(text, "⏰ Напомню ") {
				if confirmCount.Add(1) == 1 {
					close(firstConfirmEntered)
					<-releaseFirstConfirm
				}
				confirmCh <- text
			}
			body = `{"ok":true,"result":{"message_id":130,"date":0,"chat":{"id":-100784,"type":"group"},"text":"ok"}}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	bot := testutil.NewMockTelegramBot(t, tgClient)

	agent := NewAgentWithConfig(Config{
		DB:          db,
		Bot:         bot,
		BotUsername: "super_cum_lovers_bot",
		APIKey:      "",
		Now:         func() time.Time { return now },
	})

	agent.TryRespondImmediate(models.Message{
		ID: 1, Date: int(now.Unix()), Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		From: &models.User{ID: 7, Username: "denis", FirstName: "Denis"},
		Text: "@super_cum_lovers_bot Напомни завтра про встречу",
	})
	<-askCh

	// Первое уточнение ("В 14:00") захватывает черновик и доходит до отправки в Telegram.
	agent.TryRespondImmediate(models.Message{
		ID: 2, Date: int(now.Unix()), Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		From: &models.User{ID: 7, Username: "denis", FirstName: "Denis"},
		Text: "В 14:00",
	})
	<-firstConfirmEntered

	// Второе быстрое уточнение ("В 15:00") приходит пока первое ещё отправляется.
	agent.TryRespondImmediate(models.Message{
		ID: 3, Date: int(now.Unix()), Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		From: &models.User{ID: 7, Username: "denis", FirstName: "Denis"},
		Text: "В 15:00",
	})

	// Даём второй горутине добежать до проверки PendingStore, затем отпускаем первую.
	time.Sleep(50 * time.Millisecond)
	close(releaseFirstConfirm)

	select {
	case got := <-confirmCh:
		want := "⏰ Напомню 16.12 в 14:00 (Екб)"
		if got != want {
			t.Fatalf("confirmation = %q, want %q", got, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for confirmation")
	}

	if confirmCount.Load() != 1 {
		t.Fatalf("confirmCount = %d, want 1", confirmCount.Load())
	}
	pending, err := reminder.ListPending(db, chatID)
	if err != nil || len(pending) != 1 {
		t.Fatalf("expected exactly 1 reminder, got %d: %+v (err=%v)", len(pending), pending, err)
	}
	if !pending[0].RemindAt.Equal(yekatTime(t, "2026-12-16 14:00")) {
		t.Fatalf("RemindAt = %s, want 14:00", pending[0].RemindAt)
	}
}

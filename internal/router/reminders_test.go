package router_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/denis1011101/super_cm_bot/internal/game"
	"github.com/denis1011101/super_cm_bot/internal/gemini"
	"github.com/denis1011101/super_cm_bot/internal/reminder"
	"github.com/denis1011101/super_cm_bot/internal/router"
	"github.com/denis1011101/super_cm_bot/internal/storage"
	"github.com/denis1011101/super_cm_bot/internal/testutil"
	"github.com/denis1011101/super_cm_bot/internal/tg"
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

func TestShowAndDeleteRemindersCommands(t *testing.T) {
	_, teardown := testutil.SetupTestEnvironment(t, false)
	t.Cleanup(teardown)
	db, err := storage.InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	const chatID = int64(-100888)

	var replies []string
	client := &http.Client{Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot"}}`
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			replies = append(replies, r.FormValue("text"))
			body = `{"ok":true,"result":{"message_id":1,"date":0,"chat":{"id":-100888,"type":"group"},"text":"ok"}}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	messenger := tg.NewMessenger(testutil.NewMockTelegramBot(t, client), db)

	id, err := reminder.Save(db, reminder.Reminder{
		ChatID:      chatID,
		UserID:      7,
		UserMention: "@denis",
		Text:        "калик",
		EventAt:     yekatTime(t, "2026-12-20 20:00"),
		RemindAt:    yekatTime(t, "2026-12-20 14:00"),
		CreatedAt:   yekatTime(t, "2026-12-15 14:00"),
	})
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	router.ShowReminders(models.Update{Message: &models.Message{
		ID:   1,
		Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		Text: "/reminders",
	}}, messenger, db)
	if len(replies) != 1 || !strings.Contains(replies[0], "калик") || !strings.Contains(replies[0], "14:00") {
		t.Fatalf("unexpected /reminders reply: %q", replies)
	}

	// Команда другому боту не должна удалять наше напоминание.
	if router.HandleDeleteReminder(models.Update{Message: &models.Message{
		ID:   2,
		Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		Text: fmt.Sprintf("/delreminder@unrelated_bot %d", id),
	}}, messenger, db, "our_bot") {
		t.Fatal("expected /delreminder@unrelated_bot to be ignored")
	}
	if pending, err := reminder.ListPending(db, chatID); err != nil || len(pending) != 1 {
		t.Fatalf("reminder should still exist after unrelated bot command, got %d (err=%v)", len(pending), err)
	}

	// Команда с нашим @username обрабатывается корректно.
	handled := router.HandleDeleteReminder(models.Update{Message: &models.Message{
		ID:   3,
		Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		Text: fmt.Sprintf("/delreminder@Our_Bot %d", id),
	}}, messenger, db, "our_bot")
	if !handled {
		t.Fatal("expected /delreminder@Our_Bot to be handled")
	}
	if len(replies) != 2 || !strings.Contains(replies[1], "удалено") {
		t.Fatalf("unexpected /delreminder reply: %q", replies)
	}

	router.ShowReminders(models.Update{Message: &models.Message{
		ID:   4,
		Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		Text: "/reminders",
	}}, messenger, db)
	if len(replies) != 3 || replies[2] != "Активных напоминаний нет." {
		t.Fatalf("expected empty reminders reply, got %q", replies)
	}

	t.Run("long list preserves every entry in order", func(t *testing.T) {
		replies = nil
		start := time.Date(time.Now().In(reminder.Location()).Year(), 12, 20, 14, 0, 0, 0, reminder.Location())
		var want []string
		for i := range 40 {
			at := start.Add(time.Duration(i) * time.Minute)
			topic := strings.Repeat("я🎄", 100)
			id, err := reminder.Save(db, reminder.Reminder{
				ChatID: chatID, UserID: 7, Text: topic, RemindAt: at, EventAt: at.Add(time.Hour),
			})
			if err != nil {
				t.Fatal(err)
			}
			want = append(want, fmt.Sprintf("#%d — %s · напомню %s (событие %s)",
				id, topic, at.Format("02.01 в 15:04"), at.Add(time.Hour).Format("15:04")))
		}
		router.ShowReminders(models.Update{Message: &models.Message{
			ID: 5, Chat: models.Chat{ID: chatID}, Text: "/reminders",
		}}, messenger, db)
		var got []string
		for _, page := range replies {
			if n := utf8.RuneCountInString(page); n > 4096 {
				t.Fatalf("Telegram message contains %d characters, limit is 4096", n)
			}
			body, header := strings.CutPrefix(page, "Активные напоминания (Екб):\n")
			body, footer := strings.CutSuffix(body, "\n\nУдалить: /delreminder <номер>")
			if !header || !footer || body == "" {
				t.Fatal("expected a header, reminders and deletion instructions on every page")
			}
			got = append(got, strings.Split(body, "\n")...)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("listing changed or lost entries: got %d rows, want %d", len(got), len(want))
		}
	})
}

func TestRouterCreatesDirectRemindersWithoutGemini(t *testing.T) {
	_, teardown := testutil.SetupTestEnvironment(t, false)
	t.Cleanup(teardown)
	db, err := storage.InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	const chatID = int64(-100889)
	const botID = int64(123456)

	var replies []string
	client := &http.Client{Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot"}}`
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			replies = append(replies, r.FormValue("text"))
			body = `{"ok":true,"result":{"message_id":1,"date":0,"chat":{"id":-100889,"type":"group"},"text":"ok"}}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	bot := testutil.NewMockTelegramBot(t, client)
	messenger := tg.NewMessenger(bot, db)
	gameSvc := game.NewService(db, messenger, 0)
	updateRouter := router.New(router.Config{
		DB:           db,
		Messenger:    messenger,
		ChatID:       chatID,
		SelfID:       botID,
		SelfUsername: "our_bot",
		Game:         gameSvc,
		Gemini:       nil,
		EchoDelay:    func() time.Duration { return 0 },
	})

	// Регистрируем пользователя заранее, чтобы в replies не попал welcome.
	if err := storage.RegisterUser(db, 7, chatID, "denis"); err != nil {
		t.Fatalf("RegisterUser: %v", err)
	}

	// 1. Упоминание бота без Gemini.
	u1 := models.Update{
		ID: 1,
		Message: &models.Message{
			ID:   1,
			Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
			From: &models.User{ID: 7, Username: "denis"},
			Text: "@our_bot напомни через 15 минут про калик",
		},
	}
	updateRouter.HandleUpdate(context.Background(), bot, &u1)

	// 2. Reply боту без Gemini.
	u2 := models.Update{
		ID: 2,
		Message: &models.Message{
			ID:             2,
			Chat:           models.Chat{ID: chatID, Type: models.ChatTypeGroup},
			From:           &models.User{ID: 7, Username: "denis"},
			Text:           "напомни через 20 минут про чай",
			ReplyToMessage: &models.Message{ID: 99, From: &models.User{ID: botID, IsBot: true}},
		},
	}
	updateRouter.HandleUpdate(context.Background(), bot, &u2)

	if len(replies) != 2 {
		t.Fatalf("expected 2 confirmations, got %q", replies)
	}
	for i, reply := range replies {
		if !strings.HasPrefix(reply, "⏰ Напомню ") {
			t.Fatalf("reply[%d] = %q, want confirmation", i, reply)
		}
	}

	pending, err := reminder.ListPending(db, chatID)
	if err != nil || len(pending) != 2 {
		t.Fatalf("expected 2 saved reminders, got %d (err=%v)", len(pending), err)
	}
}

func TestRouterMultiTurnReminderClarificationWithoutAPIKey(t *testing.T) {
	_, teardown := testutil.SetupTestEnvironment(t, false)
	t.Cleanup(teardown)
	db, err := storage.InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	const chatID = int64(-100890)
	const botID = int64(123456)
	now := yekatTime(t, "2026-12-15 10:00")

	sentCh := make(chan string, 4)
	client := &http.Client{Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot"}}`
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			sentCh <- r.FormValue("text")
			body = `{"ok":true,"result":{"message_id":10,"date":0,"chat":{"id":-100890,"type":"group"},"text":"ok"}}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	bot := testutil.NewMockTelegramBot(t, client)
	messenger := tg.NewMessenger(bot, db)
	gameSvc := game.NewService(db, messenger, 0)
	pendingStore := reminder.NewPendingStore()

	// Агент без API-ключа + общий PendingStore с роутером (как в main.go).
	agent := gemini.NewAgentWithConfig(gemini.Config{
		DB:               db,
		Bot:              bot,
		BotUsername:      "our_bot",
		APIKey:           "",
		Now:              func() time.Time { return now },
		PendingReminders: pendingStore,
	})
	updateRouter := router.New(router.Config{
		DB:               db,
		Messenger:        messenger,
		ChatID:           chatID,
		SelfID:           botID,
		SelfUsername:     "our_bot",
		Game:             gameSvc,
		Gemini:           agent,
		PendingReminders: pendingStore,
		Now:              func() time.Time { return now },
		EchoDelay:        func() time.Duration { return 0 },
	})

	if err := storage.RegisterUser(db, 7, chatID, "denis"); err != nil {
		t.Fatalf("RegisterUser: %v", err)
	}

	// Ход 1: "Напомни завтра про встречу" (прямое обращение).
	u1 := models.Update{
		ID: 1,
		Message: &models.Message{
			ID:   1,
			Date: int(now.Unix()),
			Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
			From: &models.User{ID: 7, Username: "denis"},
			Text: "@our_bot Напомни завтра про встречу",
		},
	}
	updateRouter.HandleUpdate(context.Background(), bot, &u1)

	select {
	case got := <-sentCh:
		if got != reminder.AskTimeText {
			t.Fatalf("turn 1 reply = %q, want %q", got, reminder.AskTimeText)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for turn 1 clarification")
	}

	// Ход 2: просто "В 14:00" в чат без @mention и без reply — роутер подхватывает локальный черновик.
	u2 := models.Update{
		ID: 2,
		Message: &models.Message{
			ID:   2,
			Date: int(now.Unix()),
			Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
			From: &models.User{ID: 7, Username: "denis"},
			Text: "В 14:00",
		},
	}
	updateRouter.HandleUpdate(context.Background(), bot, &u2)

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
		t.Fatalf("unexpected reminder: %+v", pending[0])
	}
}

func TestRouterConcurrentFollowUpsWithGeminiEnabledCreateSingleReminder(t *testing.T) {
	_, teardown := testutil.SetupTestEnvironment(t, false)
	t.Cleanup(teardown)
	db, err := storage.InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	const chatID = int64(-100891)
	const botID = int64(123456)
	now := yekatTime(t, "2026-12-15 10:00")

	var llmCalls atomic.Int32
	llmServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		llmCalls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{
				map[string]any{"content": map[string]any{"parts": []any{
					map[string]any{"text": "Записал! [REMIND_AT: 2026-12-16 15:00 | встречу]"},
				}}},
			},
		})
	}))
	defer llmServer.Close()

	askCh := make(chan string, 1)
	firstConfirmEntered := make(chan struct{})
	releaseFirstConfirm := make(chan struct{})
	confirmCh := make(chan string, 4)
	var confirmCount atomic.Int32

	client := &http.Client{Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot"}}`
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			text := r.FormValue("text")
			if text == reminder.AskTimeText {
				askCh <- text
				body = `{"ok":true,"result":{"message_id":200,"date":0,"chat":{"id":-100891,"type":"group"},"text":"ok"}}`
			} else if strings.HasPrefix(text, "⏰ Напомню ") {
				if confirmCount.Add(1) == 1 {
					close(firstConfirmEntered)
					<-releaseFirstConfirm
				}
				confirmCh <- text
				body = `{"ok":true,"result":{"message_id":201,"date":0,"chat":{"id":-100891,"type":"group"},"text":"ok"}}`
			} else {
				body = `{"ok":true,"result":{"message_id":202,"date":0,"chat":{"id":-100891,"type":"group"},"text":"ok"}}`
			}
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	bot := testutil.NewMockTelegramBot(t, client)
	messenger := tg.NewMessenger(bot, db)
	gameSvc := game.NewService(db, messenger, 0)
	pendingStore := reminder.NewPendingStore()

	agent := gemini.NewAgentWithConfig(gemini.Config{
		DB:               db,
		Bot:              bot,
		BotUsername:      "our_bot",
		APIKey:           "test-key",
		APIBaseURL:       llmServer.URL,
		Model:            "gemini-4-hydrogen",
		Now:              func() time.Time { return now },
		PendingReminders: pendingStore,
		ResponseDelay:    func() time.Duration { return 0 },
	})
	updateRouter := router.New(router.Config{
		DB:               db,
		Messenger:        messenger,
		ChatID:           chatID,
		SelfID:           botID,
		SelfUsername:     "our_bot",
		Game:             gameSvc,
		Gemini:           agent,
		PendingReminders: pendingStore,
		Now:              func() time.Time { return now },
		EchoDelay:        func() time.Duration { return 0 },
	})

	if err := storage.RegisterUser(db, 7, chatID, "denis"); err != nil {
		t.Fatalf("RegisterUser: %v", err)
	}

	// Ход 1: создаём черновик.
	u1 := models.Update{
		ID: 1,
		Message: &models.Message{
			ID: 1, Date: int(now.Unix()),
			Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
			From: &models.User{ID: 7, Username: "denis"},
			Text: "@our_bot Напомни завтра про встречу",
		},
	}
	updateRouter.HandleUpdate(context.Background(), bot, &u1)
	<-askCh

	// Ход 2a: прямое уточнение "@our_bot В 14:00" забирает черновик и ждёт в Telegram sendMessage.
	u2 := models.Update{
		ID: 2,
		Message: &models.Message{
			ID: 2, Date: int(now.Unix()),
			Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
			From: &models.User{ID: 7, Username: "denis"},
			Text: "@our_bot В 14:00",
		},
	}
	updateRouter.HandleUpdate(context.Background(), bot, &u2)
	<-firstConfirmEntered

	// Ход 2b: пока первое подтверждение отправляется, приходит второе прямое уточнение "@our_bot В 15:00".
	// Оно не должно провалиться в Gemini и создать дубль.
	u3 := models.Update{
		ID: 3,
		Message: &models.Message{
			ID: 3, Date: int(now.Unix()),
			Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
			From: &models.User{ID: 7, Username: "denis"},
			Text: "@our_bot В 15:00",
		},
	}
	updateRouter.HandleUpdate(context.Background(), bot, &u3)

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

	// Ход 2c: повторный reply на то же сообщение "Эй, во сколько напомнить?" сразу после завершения
	// тоже не должен проваливаться в Gemini.
	u4 := models.Update{
		ID: 4,
		Message: &models.Message{
			ID: 4, Date: int(now.Unix()),
			Chat:           models.Chat{ID: chatID, Type: models.ChatTypeGroup},
			From:           &models.User{ID: 7, Username: "denis"},
			Text:           "В 16:00",
			ReplyToMessage: &models.Message{ID: 200, From: &models.User{ID: botID, IsBot: true}, Text: reminder.AskTimeText},
		},
	}
	updateRouter.HandleUpdate(context.Background(), bot, &u4)
	time.Sleep(50 * time.Millisecond)

	if llmCalls.Load() != 0 {
		t.Fatalf("expected 0 Gemini calls for duplicate follow-ups, got %d", llmCalls.Load())
	}
	if confirmCount.Load() != 1 {
		t.Fatalf("confirmCount = %d, want 1", confirmCount.Load())
	}
	pending, err := reminder.ListPending(db, chatID)
	if err != nil || len(pending) != 1 {
		t.Fatalf("expected exactly 1 reminder in DB, got %d: %+v (err=%v)", len(pending), pending, err)
	}
	if !pending[0].RemindAt.Equal(yekatTime(t, "2026-12-16 14:00")) {
		t.Fatalf("RemindAt = %s, want 2026-12-16 14:00", pending[0].RemindAt)
	}
}

func TestRouterPendingTimeDraftDoesNotHijackQuestionWithClockTime(t *testing.T) {
	_, teardown := testutil.SetupTestEnvironment(t, false)
	t.Cleanup(teardown)
	db, err := storage.InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	const chatID = int64(-100892)
	const botID = int64(123456)
	now := yekatTime(t, "2026-12-15 10:00")

	var llmCalls atomic.Int32
	llmServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		llmCalls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{
				map[string]any{"content": map[string]any{"parts": []any{
					map[string]any{"text": "Завтра в 15:00 будет солнечно ☀️"},
				}}},
			},
		})
	}))
	defer llmServer.Close()

	sentCh := make(chan string, 4)
	client := &http.Client{Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot"}}`
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			sentCh <- r.FormValue("text")
			body = `{"ok":true,"result":{"message_id":210,"date":0,"chat":{"id":-100892,"type":"group"},"text":"ok"}}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	bot := testutil.NewMockTelegramBot(t, client)
	messenger := tg.NewMessenger(bot, db)
	gameSvc := game.NewService(db, messenger, 0)
	pendingStore := reminder.NewPendingStore()

	agent := gemini.NewAgentWithConfig(gemini.Config{
		DB:               db,
		Bot:              bot,
		BotUsername:      "our_bot",
		APIKey:           "test-key",
		APIBaseURL:       llmServer.URL,
		Model:            "gemini-4-hydrogen",
		Now:              func() time.Time { return now },
		PendingReminders: pendingStore,
		ResponseDelay:    func() time.Duration { return 0 },
	})
	updateRouter := router.New(router.Config{
		DB:               db,
		Messenger:        messenger,
		ChatID:           chatID,
		SelfID:           botID,
		SelfUsername:     "our_bot",
		Game:             gameSvc,
		Gemini:           agent,
		PendingReminders: pendingStore,
		Now:              func() time.Time { return now },
		EchoDelay:        func() time.Duration { return 0 },
	})

	if err := storage.RegisterUser(db, 7, chatID, "denis"); err != nil {
		t.Fatalf("RegisterUser: %v", err)
	}

	// Ход 1: "Напомни завтра про встречу" -> бот уточняет время.
	u1 := models.Update{
		ID: 1,
		Message: &models.Message{
			ID: 1, Date: int(now.Unix()),
			Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
			From: &models.User{ID: 7, Username: "denis"},
			Text: "@our_bot Напомни завтра про встречу",
		},
	}
	updateRouter.HandleUpdate(context.Background(), bot, &u1)
	if got := <-sentCh; got != reminder.AskTimeText {
		t.Fatalf("turn 1 = %q, want %q", got, reminder.AskTimeText)
	}

	// Ход 2: "@our_bot какая погода завтра в 15:00?" не должен перехватываться черновиком — уходит в Gemini.
	u2 := models.Update{
		ID: 2,
		Message: &models.Message{
			ID: 2, Date: int(now.Unix()),
			Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
			From: &models.User{ID: 7, Username: "denis"},
			Text: "@our_bot какая погода завтра в 15:00?",
		},
	}
	updateRouter.HandleUpdate(context.Background(), bot, &u2)
	select {
	case got := <-sentCh:
		if got != "Завтра в 15:00 будет солнечно ☀️" {
			t.Fatalf("turn 2 = %q, want weather reply from Gemini", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Gemini weather reply")
	}
	if llmCalls.Load() != 1 {
		t.Fatalf("expected 1 Gemini call, got %d", llmCalls.Load())
	}
	if pending, err := reminder.ListPending(db, chatID); err != nil || len(pending) != 0 {
		t.Fatalf("expected 0 reminders after weather question, got %+v (err=%v)", pending, err)
	}

	// Ход 3: чистое уточнение "В 14:00" всё ещё завершает черновик.
	u3 := models.Update{
		ID: 3,
		Message: &models.Message{
			ID: 3, Date: int(now.Unix()),
			Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
			From: &models.User{ID: 7, Username: "denis"},
			Text: "В 14:00",
		},
	}
	updateRouter.HandleUpdate(context.Background(), bot, &u3)
	select {
	case got := <-sentCh:
		want := "⏰ Напомню 16.12 в 14:00 (Екб)"
		if got != want {
			t.Fatalf("turn 3 = %q, want %q", got, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for reminder confirmation")
	}
	pending, err := reminder.ListPending(db, chatID)
	if err != nil || len(pending) != 1 || !pending[0].RemindAt.Equal(yekatTime(t, "2026-12-16 14:00")) {
		t.Fatalf("expected 1 reminder at 14:00, got %+v (err=%v)", pending, err)
	}
}

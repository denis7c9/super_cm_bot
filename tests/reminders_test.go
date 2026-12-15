package tests

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/denis1011101/super_cm_bot/app"
	"github.com/denis1011101/super_cm_bot/app/handlers"
	"github.com/go-telegram/bot/models"
)

func yekatTime(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.ParseInLocation("2006-01-02 15:04", value, app.ReminderLocation())
	if err != nil {
		t.Fatalf("parse yekatTime %q: %v", value, err)
	}
	return parsed
}

func TestExtractGeminiReminder(t *testing.T) {
	now := yekatTime(t, "2026-12-15 14:00")

	t.Run("event_six_hours_before_in_yekaterinburg", func(t *testing.T) {
		cleaned, parsed := app.ExtractGeminiReminder("Записал! 😉 [REMIND: 2026-12-20 20:00 | калик]", now)
		if cleaned != "Записал! 😉" {
			t.Fatalf("cleaned = %q, want %q", cleaned, "Записал! 😉")
		}
		if parsed == nil || parsed.NeedsTime || parsed.InPast {
			t.Fatalf("unexpected parsed reminder: %+v", parsed)
		}
		if parsed.Text != "калик" {
			t.Fatalf("text = %q, want %q", parsed.Text, "калик")
		}
		wantEvent := yekatTime(t, "2026-12-20 20:00")
		wantRemind := yekatTime(t, "2026-12-20 14:00")
		if !parsed.EventAt.Equal(wantEvent) {
			t.Fatalf("EventAt = %s, want %s", parsed.EventAt, wantEvent)
		}
		if !parsed.RemindAt.Equal(wantRemind) {
			t.Fatalf("RemindAt = %s, want %s", parsed.RemindAt, wantRemind)
		}
	})

	t.Run("event_crosses_midnight", func(t *testing.T) {
		_, parsed := app.ExtractGeminiReminder("Ок [REMIND: 2026-12-21T02:00 | ночной калик]", now)
		if parsed == nil {
			t.Fatal("expected parsed reminder")
		}
		wantRemind := yekatTime(t, "2026-12-20 20:00")
		if !parsed.RemindAt.Equal(wantRemind) {
			t.Fatalf("RemindAt = %s, want %s", parsed.RemindAt, wantRemind)
		}
	})

	t.Run("date_only_requests_time", func(t *testing.T) {
		_, parsed := app.ExtractGeminiReminder("Хорошо [REMIND: 2026-12-20 | калик]", now)
		if parsed == nil || !parsed.NeedsTime {
			t.Fatalf("expected NeedsTime=true, got %+v", parsed)
		}
	})

	t.Run("exact_remind_at", func(t *testing.T) {
		_, parsed := app.ExtractGeminiReminder("Договорились [REMIND_AT: 2026-12-20 14:30 | калик]", now)
		if parsed == nil || !parsed.ExactTime {
			t.Fatalf("expected ExactTime=true, got %+v", parsed)
		}
		want := yekatTime(t, "2026-12-20 14:30")
		if !parsed.EventAt.Equal(want) || !parsed.RemindAt.Equal(want) {
			t.Fatalf("EventAt=%s RemindAt=%s, want both %s", parsed.EventAt, parsed.RemindAt, want)
		}
	})

	t.Run("short_notice_falls_back_to_one_hour_or_event", func(t *testing.T) {
		_, parsed3h := app.ExtractGeminiReminder("Ок [REMIND: 2026-12-15 17:00 | калик]", now)
		if parsed3h == nil || !parsed3h.RemindAt.Equal(yekatTime(t, "2026-12-15 16:00")) {
			t.Fatalf("3h notice RemindAt = %+v, want 16:00", parsed3h)
		}

		_, parsed30m := app.ExtractGeminiReminder("Ок [REMIND: 2026-12-15 14:30 | калик]", now)
		if parsed30m == nil || !parsed30m.RemindAt.Equal(yekatTime(t, "2026-12-15 14:30")) {
			t.Fatalf("30m notice RemindAt = %+v, want 14:30", parsed30m)
		}
	})

	t.Run("past_time_marked_in_past", func(t *testing.T) {
		_, parsed := app.ExtractGeminiReminder("Ок [REMIND: 2026-12-15 13:00 | калик]", now)
		if parsed == nil || !parsed.InPast {
			t.Fatalf("expected InPast=true, got %+v", parsed)
		}
	})
}

func TestProcessDueRemindersAndRetry(t *testing.T) {
	db := setupBotDB(t)
	const chatID = int64(-100500)

	var sentTexts []string
	failFirst := true
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		status := http.StatusOK
		body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot"}}`
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			if failFirst {
				failFirst = false
				status = http.StatusBadGateway
				body = `{"ok":false,"error_code":502,"description":"temporary error"}`
			} else {
				sentTexts = append(sentTexts, r.FormValue("text"))
				body = `{"ok":true,"result":{"message_id":42,"date":0,"chat":{"id":-100500,"type":"group"},"text":"ok"}}`
			}
		}
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	bot := newMockTelegramBot(t, client)

	_, err := app.SaveReminder(db, app.Reminder{
		ChatID:      chatID,
		UserID:      101,
		UserMention: "@denis",
		Text:        "калик",
		EventAt:     yekatTime(t, "2026-12-20 20:00"),
		RemindAt:    yekatTime(t, "2026-12-20 14:00"),
		CreatedAt:   yekatTime(t, "2026-12-15 14:00"),
	})
	if err != nil {
		t.Fatalf("SaveReminder: %v", err)
	}

	// До 14:00 Екб — молчим.
	if err := app.ProcessDueReminders(db, bot, yekatTime(t, "2026-12-20 13:59")); err != nil {
		t.Fatalf("before due: %v", err)
	}
	if len(sentTexts) != 0 {
		t.Fatalf("expected 0 messages before due, got %v", sentTexts)
	}

	// Первая попытка падает — запись не должна пометиться отправленной.
	if err := app.ProcessDueReminders(db, bot, yekatTime(t, "2026-12-20 14:00")); err == nil {
		t.Fatal("expected first send attempt to fail")
	}
	pending, err := app.ListPendingReminders(db, chatID)
	if err != nil || len(pending) != 1 {
		t.Fatalf("expected 1 pending reminder after failed send, got %d (err=%v)", len(pending), err)
	}

	// Повторная попытка успешна.
	if err := app.ProcessDueReminders(db, bot, yekatTime(t, "2026-12-20 14:01")); err != nil {
		t.Fatalf("retry send: %v", err)
	}
	wantText := "⏰ @denis, напоминаю: калик (сегодня в 20:00 Екб)"
	if len(sentTexts) != 1 || sentTexts[0] != wantText {
		t.Fatalf("sentTexts = %q, want [%q]", sentTexts, wantText)
	}

	// Повторный прогон не шлёт дубль.
	if err := app.ProcessDueReminders(db, bot, yekatTime(t, "2026-12-20 14:05")); err != nil {
		t.Fatalf("after sent: %v", err)
	}
	if len(sentTexts) != 1 {
		t.Fatalf("expected no duplicate sends, got %q", sentTexts)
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
	tgClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot"}}`
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			sentCh <- r.FormValue("text")
			body = `{"ok":true,"result":{"message_id":99,"date":0,"chat":{"id":-100777,"type":"group"},"text":"ok"}}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	bot := newMockTelegramBot(t, tgClient)

	agent := app.NewGeminiAgentWithConfig(app.GeminiAgentConfig{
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
		if got != app.ReminderAskTimeText {
			t.Fatalf("reply = %q, want %q", got, app.ReminderAskTimeText)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ask-time reply")
	}
	if !strings.Contains(lastSystemPrompt, "Asia/Yekaterinburg") || !strings.Contains(lastSystemPrompt, app.ReminderAskTimeText) {
		t.Fatalf("system prompt missing reminder instructions: %q", lastSystemPrompt)
	}
	if pending, err := app.ListPendingReminders(db, chatID); err != nil || len(pending) != 0 {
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

	pending, err := app.ListPendingReminders(db, chatID)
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

func TestShowAndDeleteRemindersCommands(t *testing.T) {
	db := setupBotDB(t)
	const chatID = int64(-100888)

	var replies []string
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot"}}`
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			replies = append(replies, r.FormValue("text"))
			body = `{"ok":true,"result":{"message_id":1,"date":0,"chat":{"id":-100888,"type":"group"},"text":"ok"}}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	bot := newMockTelegramBot(t, client)

	id, err := app.SaveReminder(db, app.Reminder{
		ChatID:      chatID,
		UserID:      7,
		UserMention: "@denis",
		Text:        "калик",
		EventAt:     yekatTime(t, "2026-12-20 20:00"),
		RemindAt:    yekatTime(t, "2026-12-20 14:00"),
		CreatedAt:   yekatTime(t, "2026-12-15 14:00"),
	})
	if err != nil {
		t.Fatalf("SaveReminder: %v", err)
	}

	handlers.ShowReminders(models.Update{Message: &models.Message{
		ID:   1,
		Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		Text: "/reminders",
	}}, bot, db)
	if len(replies) != 1 || !strings.Contains(replies[0], "калик") || !strings.Contains(replies[0], "14:00") {
		t.Fatalf("unexpected /reminders reply: %q", replies)
	}

	handled := handlers.HandleDeleteReminder(models.Update{Message: &models.Message{
		ID:   2,
		Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		Text: fmt.Sprintf("/delreminder %d", id),
	}}, bot, db)
	if !handled {
		t.Fatal("expected /delreminder to be handled")
	}
	if len(replies) != 2 || !strings.Contains(replies[1], "удалено") {
		t.Fatalf("unexpected /delreminder reply: %q", replies)
	}

	handlers.ShowReminders(models.Update{Message: &models.Message{
		ID:   3,
		Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		Text: "/reminders",
	}}, bot, db)
	if len(replies) != 3 || replies[2] != "Активных напоминаний нет." {
		t.Fatalf("expected empty reminders reply, got %q", replies)
	}
}

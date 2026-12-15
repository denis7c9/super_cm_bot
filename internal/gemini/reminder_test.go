package gemini

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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

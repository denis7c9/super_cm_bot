package router_test

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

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
}

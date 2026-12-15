package reminder_test

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/reminder"
	"github.com/denis1011101/super_cm_bot/internal/storage"
	"github.com/denis1011101/super_cm_bot/internal/testutil"
	"github.com/denis1011101/super_cm_bot/internal/tg"
)

func yekatTime(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.ParseInLocation("2006-01-02 15:04", value, reminder.Location())
	if err != nil {
		t.Fatalf("parse yekatTime %q: %v", value, err)
	}
	return parsed
}

func TestExtractFromGemini(t *testing.T) {
	now := yekatTime(t, "2026-12-15 14:00")

	t.Run("event_six_hours_before_in_yekaterinburg", func(t *testing.T) {
		cleaned, parsed := reminder.ExtractFromGemini("Записал! 😉 [REMIND: 2026-12-20 20:00 | калик]", now)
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
		_, parsed := reminder.ExtractFromGemini("Ок [REMIND: 2026-12-21T02:00 | ночной калик]", now)
		if parsed == nil {
			t.Fatal("expected parsed reminder")
		}
		wantRemind := yekatTime(t, "2026-12-20 20:00")
		if !parsed.RemindAt.Equal(wantRemind) {
			t.Fatalf("RemindAt = %s, want %s", parsed.RemindAt, wantRemind)
		}
	})

	t.Run("date_only_requests_time", func(t *testing.T) {
		_, parsed := reminder.ExtractFromGemini("Хорошо [REMIND: 2026-12-20 | калик]", now)
		if parsed == nil || !parsed.NeedsTime {
			t.Fatalf("expected NeedsTime=true, got %+v", parsed)
		}
	})

	t.Run("exact_remind_at", func(t *testing.T) {
		_, parsed := reminder.ExtractFromGemini("Договорились [REMIND_AT: 2026-12-20 14:30 | калик]", now)
		if parsed == nil || !parsed.ExactTime {
			t.Fatalf("expected ExactTime=true, got %+v", parsed)
		}
		want := yekatTime(t, "2026-12-20 14:30")
		if !parsed.EventAt.Equal(want) || !parsed.RemindAt.Equal(want) {
			t.Fatalf("EventAt=%s RemindAt=%s, want both %s", parsed.EventAt, parsed.RemindAt, want)
		}
	})

	t.Run("short_notice_falls_back_to_one_hour_or_event", func(t *testing.T) {
		_, parsed3h := reminder.ExtractFromGemini("Ок [REMIND: 2026-12-15 17:00 | калик]", now)
		if parsed3h == nil || !parsed3h.RemindAt.Equal(yekatTime(t, "2026-12-15 16:00")) {
			t.Fatalf("3h notice RemindAt = %+v, want 16:00", parsed3h)
		}

		_, parsed30m := reminder.ExtractFromGemini("Ок [REMIND: 2026-12-15 14:30 | калик]", now)
		if parsed30m == nil || !parsed30m.RemindAt.Equal(yekatTime(t, "2026-12-15 14:30")) {
			t.Fatalf("30m notice RemindAt = %+v, want 14:30", parsed30m)
		}
	})

	t.Run("past_time_marked_in_past", func(t *testing.T) {
		_, parsed := reminder.ExtractFromGemini("Ок [REMIND: 2026-12-15 13:00 | калик]", now)
		if parsed == nil || !parsed.InPast {
			t.Fatalf("expected InPast=true, got %+v", parsed)
		}
	})
}

func TestProcessDueAndRetry(t *testing.T) {
	_, teardown := testutil.SetupTestEnvironment(t, false)
	t.Cleanup(teardown)
	db, err := storage.InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	const chatID = int64(-100500)

	var sentTexts []string
	failFirst := true
	client := &http.Client{Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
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
	messenger := tg.NewMessenger(testutil.NewMockTelegramBot(t, client), db)

	_, err = reminder.Save(db, reminder.Reminder{
		ChatID:      chatID,
		UserID:      101,
		UserMention: "@denis",
		Text:        "калик",
		EventAt:     yekatTime(t, "2026-12-20 20:00"),
		RemindAt:    yekatTime(t, "2026-12-20 14:00"),
		CreatedAt:   yekatTime(t, "2026-12-15 14:00"),
	})
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	// До 14:00 Екб — молчим.
	if err := reminder.ProcessDue(db, messenger, yekatTime(t, "2026-12-20 13:59")); err != nil {
		t.Fatalf("before due: %v", err)
	}
	if len(sentTexts) != 0 {
		t.Fatalf("expected 0 messages before due, got %v", sentTexts)
	}

	// Первая попытка падает — запись не должна пометиться отправленной.
	if err := reminder.ProcessDue(db, messenger, yekatTime(t, "2026-12-20 14:00")); err == nil {
		t.Fatal("expected first send attempt to fail")
	}
	pending, err := reminder.ListPending(db, chatID)
	if err != nil || len(pending) != 1 {
		t.Fatalf("expected 1 pending reminder after failed send, got %d (err=%v)", len(pending), err)
	}

	// Повторная попытка успешна.
	if err := reminder.ProcessDue(db, messenger, yekatTime(t, "2026-12-20 14:01")); err != nil {
		t.Fatalf("retry send: %v", err)
	}
	wantText := "⏰ @denis, напоминаю: калик (сегодня в 20:00 Екб)"
	if len(sentTexts) != 1 || sentTexts[0] != wantText {
		t.Fatalf("sentTexts = %q, want [%q]", sentTexts, wantText)
	}

	// Повторный прогон не шлёт дубль.
	if err := reminder.ProcessDue(db, messenger, yekatTime(t, "2026-12-20 14:05")); err != nil {
		t.Fatalf("after sent: %v", err)
	}
	if len(sentTexts) != 1 {
		t.Fatalf("expected no duplicate sends, got %q", sentTexts)
	}
}

package holiday_test

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/holiday"
	"github.com/denis1011101/super_cm_bot/internal/storage"
	"github.com/denis1011101/super_cm_bot/internal/testutil"
)

func TestAnnounceMissingChineseNewYearDates(t *testing.T) {
	_, teardown := testutil.SetupTestEnvironment(t, false)
	t.Cleanup(teardown)
	db, err := storage.InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	const botID = int64(123456)
	const chatID = int64(-987654321)
	var messages []string
	client := &http.Client{Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		status := http.StatusOK
		body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot"}}`
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			messages = append(messages, r.FormValue("text"))
			body = `{"ok":true,"result":{"message_id":1,"date":0,"chat":{"id":-987654321,"type":"group"},"text":"ok"}}`
			if len(messages) == 1 {
				status = http.StatusBadRequest
				body = `{"ok":false,"error_code":400,"description":"Chat unavailable"}`
			}
		}
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	bot := testutil.NewMockTelegramBot(t, client)
	day := func(date string) time.Time {
		now, err := time.Parse(time.DateOnly, date)
		if err != nil {
			t.Fatal(err)
		}
		return now
	}

	// Даты заданы (2030) или ещё рано (до 14 января): молчим.
	for _, date := range []string{"2030-01-20", "2030-02-10", "2031-01-13", "2031-03-01"} {
		if err := holiday.AnnounceMissingChineseNewYearDates(db, bot, botID, chatID, day(date)); err != nil || len(messages) != 0 {
			t.Fatalf("%s: sent %d messages, err = %v", date, len(messages), err)
		}
	}

	// Первая отправка падает и не должна считаться выполненной.
	if err := holiday.AnnounceMissingChineseNewYearDates(db, bot, botID, chatID, day("2031-01-14")); err == nil {
		t.Fatal("expected the first reminder to fail")
	}
	for _, date := range []string{"2031-01-14", "2031-01-15", "2031-02-01"} {
		if err := holiday.AnnounceMissingChineseNewYearDates(db, bot, botID, chatID, day(date)); err != nil {
			t.Fatalf("%s: %v", date, err)
		}
	}
	// Следующий год тоже не задан и получает своё напоминание.
	if err := holiday.AnnounceMissingChineseNewYearDates(db, bot, botID, chatID, day("2032-01-14")); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"Эй админ, не заданы даты китайского нового года на 2031 год, когда будем отмечать? 🏮",
		"Эй админ, не заданы даты китайского нового года на 2031 год, когда будем отмечать? 🏮",
		"Эй админ, не заданы даты китайского нового года на 2032 год, когда будем отмечать? 🏮",
	}
	if len(messages) != len(want) {
		t.Fatalf("messages = %q, want %q", messages, want)
	}
	for i := range want {
		if messages[i] != want[i] {
			t.Errorf("message %d = %q, want %q", i, messages[i], want[i])
		}
	}
}

package gemini

import (
	"strings"
	"testing"
	"time"

	"github.com/denis7c9/super_cm_bot/internal/holiday"
)

func TestHolidayPromptsDistinguishEveAndDayAcrossYekaterinburgMidnight(t *testing.T) {
	tests := []struct {
		name         string
		utc          string
		wantChat     string
		wantNotChat  string
		wantReminder string
		wantJoke     string
	}{
		{
			name:         "christmas_eve",
			utc:          "2026-12-24T18:59:59Z",
			wantChat:     "С наступающим Рождеством!",
			wantNotChat:  "С наступившим Рождеством!",
			wantReminder: "С наступающим Рождеством!",
			wantJoke:     "канун Рождества",
		},
		{
			name:         "christmas_day",
			utc:          "2026-12-24T19:00:00Z",
			wantChat:     "С наступившим Рождеством!",
			wantNotChat:  "С наступающим Рождеством!",
			wantReminder: "С наступившим Рождеством!",
			wantJoke:     "Рождество (уже наступило)",
		},
		{
			name:         "new_year_eve",
			utc:          "2026-12-31T18:59:59Z",
			wantChat:     "С наступающим Новым годом!",
			wantNotChat:  "С наступившим Новым годом!",
			wantReminder: "С наступающим Новым годом!",
			wantJoke:     "канун Нового года",
		},
		{
			name:         "new_year_day",
			utc:          "2026-12-31T19:00:00Z",
			wantChat:     "С наступившим Новым годом!",
			wantNotChat:  "С наступающим Новым годом!",
			wantReminder: "С наступившим Новым годом!",
			wantJoke:     "Новый год (уже наступил)",
		},
		{
			name:         "orthodox_christmas_eve_overrides_new_year",
			utc:          "2027-01-05T19:00:00Z",
			wantChat:     "С наступающим Рождеством!",
			wantNotChat:  "С наступившим Рождеством!",
			wantReminder: "С наступающим Рождеством!",
			wantJoke:     "канун православного Рождества",
		},
		{
			name:         "orthodox_christmas_day",
			utc:          "2027-01-06T19:00:00Z",
			wantChat:     "С наступившим Рождеством!",
			wantNotChat:  "С наступающим Рождеством!",
			wantReminder: "С наступившим Рождеством!",
			wantJoke:     "Православное Рождество (уже наступило)",
		},
		{
			name:         "old_new_year_eve",
			utc:          "2027-01-12T19:00:00Z",
			wantChat:     "С наступающим старым Новым годом!",
			wantNotChat:  "С наступившим старым Новым годом!",
			wantReminder: "С наступающим старым Новым годом!",
			wantJoke:     "канун Старого Нового года",
		},
		{
			name:         "old_new_year_day",
			utc:          "2027-01-13T19:00:00Z",
			wantChat:     "С наступившим старым Новым годом!",
			wantNotChat:  "С наступающим старым Новым годом!",
			wantReminder: "С наступившим старым Новым годом!",
			wantJoke:     "Старый Новый год (уже наступил)",
		},
		{
			name:         "chinese_new_year_eve",
			utc:          "2027-02-04T19:00:00Z",
			wantChat:     "С наступающим китайским Новым годом!",
			wantNotChat:  "С наступившим китайским Новым годом!",
			wantReminder: "С наступающим китайским Новым годом!",
			wantJoke:     "канун Китайского Нового года",
		},
		{
			name:         "chinese_new_year_day",
			utc:          "2027-02-05T19:00:00Z",
			wantChat:     "С наступившим китайским Новым годом!",
			wantNotChat:  "С наступающим китайским Новым годом!",
			wantReminder: "С наступившим китайским Новым годом!",
			wantJoke:     "Китайский Новый год (уже наступил)",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			now, err := time.Parse(time.RFC3339, tt.utc)
			if err != nil {
				t.Fatal(err)
			}

			// getPersonas adds HOLIDAY on 2 of 3 calls; sample until present.
			sawHoliday := false
			for range 60 {
				sys, _ := getPersonas("Привет", now)
				if strings.Contains(sys, "HOLIDAY:") {
					sawHoliday = true
					if !strings.Contains(sys, tt.wantChat) || strings.Contains(sys, tt.wantNotChat) {
						t.Fatalf("getPersonas(%s) = %q, want %q and not %q", tt.utc, sys, tt.wantChat, tt.wantNotChat)
					}
					break
				}
			}
			if !sawHoliday {
				t.Fatalf("getPersonas(%s) never emitted HOLIDAY block in 60 samples", tt.utc)
			}

			rem := reminderDeliverySystemPrompt(now)
			if !strings.Contains(rem, tt.wantReminder) {
				t.Fatalf("reminderDeliverySystemPrompt(%s) = %q, want %q", tt.utc, rem, tt.wantReminder)
			}
			h := holiday.At(now)
			if h.IsEve() && !strings.Contains(rem, "do NOT say the holiday has already arrived") {
				t.Fatalf("reminderDeliverySystemPrompt(%s) missing eve guard: %q", tt.utc, rem)
			}

			_, jokeUser := buildGameJokePrompts(GameJokePromptInput{
				IsPersonal: false,
				Now:        now,
				Holiday:    h,
			})
			if !strings.Contains(jokeUser, tt.wantJoke) {
				t.Fatalf("buildGameJokePrompts(%s) = %q, want %q", tt.utc, jokeUser, tt.wantJoke)
			}
			if h.IsEve() && !strings.Contains(jokeUser, "только с наступающим") {
				t.Fatalf("buildGameJokePrompts(%s) missing eve guard: %q", tt.utc, jokeUser)
			}
		})
	}
}

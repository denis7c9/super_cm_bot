package reminder

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/storage"
	"github.com/denis1011101/super_cm_bot/internal/testutil"
	"github.com/denis1011101/super_cm_bot/internal/tg"
	"github.com/go-telegram/bot/models"
)

func yekatTime(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.ParseInLocation("2006-01-02 15:04", value, Location())
	if err != nil {
		t.Fatalf("parse yekatTime %q: %v", value, err)
	}
	return parsed
}

func TestExtractFromGemini(t *testing.T) {
	now := yekatTime(t, "2026-12-15 14:00")

	t.Run("event_six_hours_before_in_yekaterinburg", func(t *testing.T) {
		cleaned, parsed := ExtractFromGemini("Записал! 😉 [REMIND: 2026-12-20 20:00 | калик]", now)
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
		_, parsed := ExtractFromGemini("Ок [REMIND: 2026-12-21T02:00 | ночной калик]", now)
		if parsed == nil {
			t.Fatal("expected parsed reminder")
		}
		wantRemind := yekatTime(t, "2026-12-20 20:00")
		if !parsed.RemindAt.Equal(wantRemind) {
			t.Fatalf("RemindAt = %s, want %s", parsed.RemindAt, wantRemind)
		}
	})

	t.Run("date_only_requests_time", func(t *testing.T) {
		_, parsed := ExtractFromGemini("Хорошо [REMIND: 2026-12-20 | калик]", now)
		if parsed == nil || !parsed.NeedsTime {
			t.Fatalf("expected NeedsTime=true, got %+v", parsed)
		}
	})

	t.Run("exact_remind_at", func(t *testing.T) {
		_, parsed := ExtractFromGemini("Договорились [REMIND_AT: 2026-12-20 14:30 | калик]", now)
		if parsed == nil || !parsed.ExactTime {
			t.Fatalf("expected ExactTime=true, got %+v", parsed)
		}
		want := yekatTime(t, "2026-12-20 14:30")
		if !parsed.EventAt.Equal(want) || !parsed.RemindAt.Equal(want) {
			t.Fatalf("EventAt=%s RemindAt=%s, want both %s", parsed.EventAt, parsed.RemindAt, want)
		}
	})

	t.Run("short_notice_falls_back_to_one_hour_or_event", func(t *testing.T) {
		_, parsed3h := ExtractFromGemini("Ок [REMIND: 2026-12-15 17:00 | калик]", now)
		if parsed3h == nil || !parsed3h.RemindAt.Equal(yekatTime(t, "2026-12-15 16:00")) {
			t.Fatalf("3h notice RemindAt = %+v, want 16:00", parsed3h)
		}

		_, parsed30m := ExtractFromGemini("Ок [REMIND: 2026-12-15 14:30 | калик]", now)
		if parsed30m == nil || !parsed30m.RemindAt.Equal(yekatTime(t, "2026-12-15 14:30")) {
			t.Fatalf("30m notice RemindAt = %+v, want 14:30", parsed30m)
		}
	})

	t.Run("past_time_marked_in_past", func(t *testing.T) {
		_, parsed := ExtractFromGemini("Ок [REMIND: 2026-12-15 13:00 | калик]", now)
		if parsed == nil || !parsed.InPast {
			t.Fatalf("expected InPast=true, got %+v", parsed)
		}
	})
}

func TestParseDirectRequest(t *testing.T) {
	now := yekatTime(t, "2026-12-15 23:05")

	t.Run("screenshot_case_dot_time_23_20", func(t *testing.T) {
		parsed, ok := ParseDirectRequest("@super_cum_lovers_bot напомни в 23.20 про калик плиз", "super_cum_lovers_bot", now)
		if !ok || parsed == nil {
			t.Fatalf("expected local parse to succeed, got ok=%v parsed=%+v", ok, parsed)
		}
		if parsed.NeedsTime || parsed.NeedsText || parsed.InPast || !parsed.ExactTime {
			t.Fatalf("unexpected flags: %+v", parsed)
		}
		if parsed.Text != "калик" {
			t.Fatalf("Text = %q, want %q", parsed.Text, "калик")
		}
		want := yekatTime(t, "2026-12-15 23:20")
		if !parsed.RemindAt.Equal(want) || !parsed.EventAt.Equal(want) {
			t.Fatalf("RemindAt=%s EventAt=%s, want both %s", parsed.RemindAt, parsed.EventAt, want)
		}
	})

	t.Run("colon_time_without_mention_reply", func(t *testing.T) {
		parsed, ok := ParseDirectRequest("напомни в 23:20 про калик", "super_cum_lovers_bot", now)
		if !ok || parsed == nil || parsed.Text != "калик" || !parsed.RemindAt.Equal(yekatTime(t, "2026-12-15 23:20")) {
			t.Fatalf("unexpected result: ok=%v parsed=%+v", ok, parsed)
		}
	})

	t.Run("relative_minutes_and_hours", func(t *testing.T) {
		p1, ok := ParseDirectRequest("@bot напомни через 15 минут про калик", "bot", now)
		if !ok || p1.Text != "калик" || !p1.ExactTime || !p1.RemindAt.Equal(yekatTime(t, "2026-12-15 23:20")) {
			t.Fatalf("15m: ok=%v parsed=%+v", ok, p1)
		}

		p2, ok := ParseDirectRequest("@bot напомни через 2 часа выключить духовку", "bot", now)
		if !ok || p2.Text != "выключить духовку" || !p2.ExactTime || !p2.RemindAt.Equal(yekatTime(t, "2026-12-16 01:05")) {
			t.Fatalf("2h: ok=%v parsed=%+v", ok, p2)
		}

		p3, ok := ParseDirectRequest("@bot напомни через 1 час 30 минут проверить билд", "bot", now)
		if !ok || p3.Text != "проверить билд" || !p3.ExactTime || !p3.RemindAt.Equal(yekatTime(t, "2026-12-16 00:35")) {
			t.Fatalf("1h30m: ok=%v parsed=%+v", ok, p3)
		}
	})

	t.Run("tomorrow_explicit_send_vs_event_lead_time", func(t *testing.T) {
		// Время сразу после «напомни» — явное время отправки.
		explicit, ok := ParseDirectRequest("@bot напомни завтра в 14.30 про созвон", "bot", now)
		if !ok || !explicit.ExactTime || explicit.Text != "созвон" {
			t.Fatalf("explicit: ok=%v parsed=%+v", ok, explicit)
		}
		if !explicit.RemindAt.Equal(yekatTime(t, "2026-12-16 14:30")) || !explicit.EventAt.Equal(yekatTime(t, "2026-12-16 14:30")) {
			t.Fatalf("explicit times: RemindAt=%s EventAt=%s", explicit.RemindAt, explicit.EventAt)
		}

		// Время после темы — время события -> правило 6 часов заранее.
		ev, ok := ParseDirectRequest("@bot напомни про созвон завтра в 20:00", "bot", now)
		if !ok || ev.ExactTime || ev.Text != "созвон" {
			t.Fatalf("event: ok=%v parsed=%+v", ok, ev)
		}
		if !ev.EventAt.Equal(yekatTime(t, "2026-12-16 20:00")) || !ev.RemindAt.Equal(yekatTime(t, "2026-12-16 14:00")) {
			t.Fatalf("event times: EventAt=%s RemindAt=%s", ev.EventAt, ev.RemindAt)
		}

		// Явное «ровно» после темы имеет приоритет как время отправки.
		exactAfter, ok := ParseDirectRequest("@bot напомни про созвон завтра ровно в 20:00", "bot", now)
		if !ok || !exactAfter.ExactTime || !exactAfter.RemindAt.Equal(yekatTime(t, "2026-12-16 20:00")) {
			t.Fatalf("exactAfter: ok=%v parsed=%+v", ok, exactAfter)
		}

		// Два времени: явное время отправки + время события.
		both, ok := ParseDirectRequest("@bot напомни завтра в 14:00 про калик в 20:00", "bot", now)
		if !ok || !both.ExactTime || both.Text != "калик" {
			t.Fatalf("both: ok=%v parsed=%+v", ok, both)
		}
		if !both.RemindAt.Equal(yekatTime(t, "2026-12-16 14:00")) || !both.EventAt.Equal(yekatTime(t, "2026-12-16 20:00")) {
			t.Fatalf("both times: RemindAt=%s EventAt=%s", both.RemindAt, both.EventAt)
		}
	})

	t.Run("preserves_leading_preposition_in_topic", func(t *testing.T) {
		p, ok := ParseDirectRequest("@bot напомни в 23:20 в зал пойти", "bot", now)
		if !ok || p.Text != "в зал пойти" {
			t.Fatalf("expected 'в зал пойти', got ok=%v parsed=%+v", ok, p)
		}
	})

	t.Run("insufficient_data_or_past_clarifies", func(t *testing.T) {
		noTime, ok := ParseDirectRequest("@bot напомни завтра про калик", "bot", now)
		if !ok || !noTime.NeedsTime {
			t.Fatalf("expected NeedsTime, got ok=%v parsed=%+v", ok, noTime)
		}

		noText, ok := ParseDirectRequest("@bot напомни в 23.20", "bot", now)
		if !ok || !noText.NeedsText {
			t.Fatalf("expected NeedsText, got ok=%v parsed=%+v", ok, noText)
		}

		past, ok := ParseDirectRequest("@bot напомни в 22.00 про калик", "bot", now)
		if !ok || !past.InPast {
			t.Fatalf("expected InPast, got ok=%v parsed=%+v", ok, past)
		}
	})

	t.Run("review_edge_cases_at_10_00", func(t *testing.T) {
		morning := yekatTime(t, "2026-12-15 10:00")

		// 1. Напомни в 23.20 про калик -> 23:20
		p1, ok := ParseDirectRequest("Напомни в 23.20 про калик", "bot", morning)
		if !ok || p1.Text != "калик" || !p1.ExactTime || !p1.RemindAt.Equal(yekatTime(t, "2026-12-15 23:20")) {
			t.Fatalf("case 1: ok=%v parsed=%+v", ok, p1)
		}

		// 2. Напомни через 1 час 30 минут позвонить -> 11:30
		p2, ok := ParseDirectRequest("Напомни через 1 час 30 минут позвонить", "bot", morning)
		if !ok || p2.Text != "позвонить" || !p2.ExactTime || !p2.RemindAt.Equal(yekatTime(t, "2026-12-15 11:30")) {
			t.Fatalf("case 2: ok=%v parsed=%+v", ok, p2)
		}

		// 3. Напомни через час 30 минут позвонить -> 11:30
		p3, ok := ParseDirectRequest("Напомни через час 30 минут позвонить", "bot", morning)
		if !ok || p3.Text != "позвонить" || !p3.ExactTime || !p3.RemindAt.Equal(yekatTime(t, "2026-12-15 11:30")) {
			t.Fatalf("case 3: ok=%v parsed=%+v", ok, p3)
		}

		// 4. Напомни про созвон в 20:00 за 2 часа -> EventAt=20:00, RemindAt=18:00
		p4, ok := ParseDirectRequest("Напомни про созвон в 20:00 за 2 часа", "bot", morning)
		if !ok || p4.Text != "созвон" || !p4.EventAt.Equal(yekatTime(t, "2026-12-15 20:00")) || !p4.RemindAt.Equal(yekatTime(t, "2026-12-15 18:00")) {
			t.Fatalf("case 4: ok=%v parsed=%+v", ok, p4)
		}

		// 5. Напомни на 20.12 про встречу -> дата 20.12 без времени, просит уточнить время
		p5, ok := ParseDirectRequest("Напомни на 20.12 про встречу", "bot", morning)
		if !ok || !p5.NeedsTime || p5.Text != "встречу" || !p5.HasDate || !p5.Date.Equal(yekatTime(t, "2026-12-20 00:00")) {
			t.Fatalf("case 5: ok=%v parsed=%+v", ok, p5)
		}

		// 6. Напомни про встречу в 20:00. (точка в конце) -> распознаёт время
		p6, ok := ParseDirectRequest("Напомни про встречу в 20:00.", "bot", morning)
		if !ok || p6.NeedsTime || p6.Text != "встречу" || !p6.EventAt.Equal(yekatTime(t, "2026-12-15 20:00")) || !p6.RemindAt.Equal(yekatTime(t, "2026-12-15 14:00")) {
			t.Fatalf("case 6: ok=%v parsed=%+v", ok, p6)
		}

		// Бонус: явное время с точкой в конце предложения ("в 23.20.").
		p7, ok := ParseDirectRequest("Напомни в 23.20 про калик.", "bot", morning)
		if !ok || p7.NeedsTime || p7.Text != "калик" || !p7.RemindAt.Equal(yekatTime(t, "2026-12-15 23:20")) {
			t.Fatalf("case 7: ok=%v parsed=%+v", ok, p7)
		}

		// Порядок даты и времени не должен менять правило явного времени отправки.
		for _, tc := range []struct {
			input      string
			wantRemind string
			wantEvent  string
			wantExact  bool
		}{
			{"Напомни 20.12 в 14:00 про встречу", "2026-12-20 14:00", "2026-12-20 14:00", true},
			{"Напомни в 14:00 20.12 про встречу", "2026-12-20 14:00", "2026-12-20 14:00", true},
			{"Напомни на 20.12 в 14:00 про встречу", "2026-12-20 14:00", "2026-12-20 14:00", true},
			{"В 14:00 20.12 напомни про встречу", "2026-12-20 14:00", "2026-12-20 14:00", true},
			{"20.12 в 14:00 напомни про встречу", "2026-12-20 14:00", "2026-12-20 14:00", true},
			// Время после темы — время события -> правило 6 часов заранее в обоих порядках.
			{"Напомни про встречу 20.12 в 14:00", "2026-12-20 08:00", "2026-12-20 14:00", false},
			{"Напомни про встречу в 14:00 20.12", "2026-12-20 08:00", "2026-12-20 14:00", false},
		} {
			p, ok := ParseDirectRequest(tc.input, "bot", morning)
			if !ok || p == nil {
				t.Fatalf("%q: expected parse success, got ok=%v parsed=%+v", tc.input, ok, p)
			}
			if p.Text != "встречу" || p.ExactTime != tc.wantExact ||
				!p.RemindAt.Equal(yekatTime(t, tc.wantRemind)) || !p.EventAt.Equal(yekatTime(t, tc.wantEvent)) {
				t.Fatalf("%q: got Text=%q Exact=%v RemindAt=%s EventAt=%s; want Text=встречу Exact=%v RemindAt=%s EventAt=%s",
					tc.input, p.Text, p.ExactTime, p.RemindAt, p.EventAt, tc.wantExact, tc.wantRemind, tc.wantEvent)
			}
		}
	})

	t.Run("complex_and_non_reminders_fall_through_to_gemini", func(t *testing.T) {
		for _, text := range []string{
			"@bot напомни плиз калик 20 декабря в 20:00",
			"@bot напомни в пятницу в 18:00 про бар",
			"@bot напомни завтра вечером про калик",
			"@bot напомни 20.12.2026 про калик",
			"@bot напомни как зовут актёра из матрицы?",
			"@bot не напоминай про работу",
			"@bot привет, как дела?",
		} {
			if p, ok := ParseDirectRequest(text, "bot", now); ok {
				t.Errorf("ParseDirectRequest(%q) unexpectedly matched: %+v", text, p)
			}
		}
	})
}

func TestHandleDirectMessageWithoutGemini(t *testing.T) {
	_, teardown := testutil.SetupTestEnvironment(t, false)
	t.Cleanup(teardown)
	db, err := storage.InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	var replies []string
	client := &http.Client{Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot"}}`
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			replies = append(replies, r.FormValue("text"))
			body = `{"ok":true,"result":{"message_id":7,"date":0,"chat":{"id":-100500,"type":"group"},"text":"ok"}}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	messenger := tg.NewMessenger(testutil.NewMockTelegramBot(t, client), db)

	now := yekatTime(t, "2026-12-15 23:05")
	const chatID = int64(-100500)
	pendingStore := NewPendingStore()
	handled := HandleDirectMessage(db, messenger, pendingStore, models.Message{
		ID:   1,
		Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		From: &models.User{ID: 7, Username: "denis"},
		Text: "@super_cum_lovers_bot напомни в 23.20 про калик плиз",
	}, "super_cum_lovers_bot", true, now)
	if !handled {
		t.Fatal("expected HandleDirectMessage to handle the reminder")
	}
	if len(replies) != 1 || replies[0] != "⏰ Напомню 15.12 в 23:20 (Екб)" {
		t.Fatalf("replies = %q, want exact 23:20 confirmation", replies)
	}
	pending, err := ListPending(db, chatID)
	if err != nil || len(pending) != 1 || pending[0].Text != "калик" || !pending[0].RemindAt.Equal(yekatTime(t, "2026-12-15 23:20")) {
		t.Fatalf("pending = %+v, err = %v", pending, err)
	}

	// Неполные данные — уточняет и запоминает черновик, ничего не сохраняя в БД.
	HandleDirectMessage(db, messenger, pendingStore, models.Message{
		ID:   2,
		Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		From: &models.User{ID: 7, Username: "denis"},
		Text: "@super_cum_lovers_bot напомни завтра про встречу",
	}, "super_cum_lovers_bot", true, now)
	if len(replies) != 2 || replies[1] != AskTimeText {
		t.Fatalf("replies[1] = %q, want %q", replies[1], AskTimeText)
	}
	if pending, _ := ListPending(db, chatID); len(pending) != 1 {
		t.Fatalf("expected still 1 reminder after clarification, got %d", len(pending))
	}

	// Посторонний чат с временем от того же пользователя (не прямой) не перехватывается.
	if HandleDirectMessage(db, messenger, pendingStore, models.Message{
		ID:   3,
		Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		From: &models.User{ID: 7, Username: "denis"},
		Text: "я вчера в 14:00 ел пиццу",
	}, "super_cum_lovers_bot", false, now.Add(time.Minute)) {
		t.Fatal("expected unrelated chat with clock time not to trigger follow-up")
	}

	// Другой пользователь не завершает чужой черновик.
	if HandleDirectMessage(db, messenger, pendingStore, models.Message{
		ID:   4,
		Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		From: &models.User{ID: 8, Username: "other"},
		Text: "В 14:00",
	}, "super_cum_lovers_bot", false, now.Add(time.Minute)) {
		t.Fatal("expected other user not to resolve Denis's draft")
	}

	// Автор отвечает "В 14:00" (даже без @mention) -> напоминание на завтра 14:00 сохраняется!
	if !HandleDirectMessage(db, messenger, pendingStore, models.Message{
		ID:   5,
		Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		From: &models.User{ID: 7, Username: "denis"},
		Text: "В 14:00",
	}, "super_cum_lovers_bot", false, now.Add(time.Minute)) {
		t.Fatal("expected follow-up 'В 14:00' to resolve pending draft")
	}
	if len(replies) != 3 || replies[2] != "⏰ Напомню 16.12 в 14:00 (Екб)" {
		t.Fatalf("replies[2] = %q, want tomorrow 14:00 confirmation", replies[2])
	}
	pending, err = ListPending(db, chatID)
	if err != nil || len(pending) != 2 {
		t.Fatalf("expected 2 saved reminders after follow-up, got %d (err=%v)", len(pending), err)
	}
	if pending[1].Text != "встречу" || !pending[1].RemindAt.Equal(yekatTime(t, "2026-12-16 14:00")) {
		t.Fatalf("unexpected follow-up reminder: %+v", pending[1])
	}

	// Уточнение после даты "на 20.12" -> сохраняет именно на 20.12.
	HandleDirectMessage(db, messenger, pendingStore, models.Message{
		ID:   6,
		Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		From: &models.User{ID: 7, Username: "denis"},
		Text: "@super_cum_lovers_bot Напомни на 20.12 про встречу",
	}, "super_cum_lovers_bot", true, now.Add(2*time.Minute))
	if len(replies) != 4 || replies[3] != AskTimeText {
		t.Fatalf("replies[3] = %q, want %q", replies[3], AskTimeText)
	}
	if !HandleDirectMessage(db, messenger, pendingStore, models.Message{
		ID:   7,
		Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		From: &models.User{ID: 7, Username: "denis"},
		Text: "В 14:00",
	}, "super_cum_lovers_bot", false, now.Add(3*time.Minute)) {
		t.Fatal("expected follow-up after 20.12 to resolve")
	}
	pending, err = ListPending(db, chatID)
	if err != nil || len(pending) != 3 || !pending[2].RemindAt.Equal(yekatTime(t, "2026-12-20 14:00")) {
		t.Fatalf("expected reminder on 2026-12-20 14:00, got %+v (err=%v)", pending, err)
	}
}

func TestRelativeReminderTopicFollowUpKeepsDeadline(t *testing.T) {
	start := yekatTime(t, "2026-12-20 23:55")
	deadline := start.Add(10 * time.Minute)
	request, ok := ParseDirectRequest("@bot напомни через 10 минут", "bot", start)
	if !ok || !request.NeedsText {
		t.Fatalf("expected a missing topic, got %+v", request)
	}
	reply := models.Message{
		Chat: models.Chat{ID: -100500}, From: &models.User{ID: 7},
		Text: "про встречу", ReplyToMessage: &models.Message{ID: 42},
	}
	for _, delay := range []time.Duration{5 * time.Minute, 10 * time.Minute, 12 * time.Minute} {
		t.Run(delay.String(), func(t *testing.T) {
			store := NewPendingStore()
			seq := store.SaveDraft(reply.Chat.ID, reply.From.ID, request, start.UTC())
			store.SetPromptMessageID(reply.Chat.ID, reply.From.ID, seq, 42)
			now := start.Add(delay)
			match, ok := store.ResolveFollowUp(reply, "bot", true, now)
			p := match.Parsed
			if !ok || p == nil || !p.RemindAt.Equal(deadline) || !p.EventAt.Equal(deadline) {
				t.Fatalf("got %+v, want the original deadline %v", p, deadline)
			}
			clarification, needed := ClarificationFor(p)
			if now.Before(deadline) {
				if needed || p.Text != "встречу" {
					t.Fatalf("expected a complete reminder, got %+v", p)
				}
				return
			}
			if !needed || !p.InPast || !strings.Contains(clarification, "прошло") {
				t.Fatalf("expected an expired deadline warning, got %q", clarification)
			}
			if _, ok := store.ResolveFollowUp(reply, "bot", true, now); ok {
				t.Fatal("expired relative draft still captures replies")
			}
		})
	}
}

func TestPendingDraftCancelAndDialogIsolation(t *testing.T) {
	_, teardown := testutil.SetupTestEnvironment(t, false)
	t.Cleanup(teardown)
	db, err := storage.InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	var (
		mu      sync.Mutex
		replies []string
		nextID  = 100
	)
	client := &http.Client{Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot"}}`
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			mu.Lock()
			nextID++
			id := nextID
			replies = append(replies, r.FormValue("text"))
			mu.Unlock()
			body = `{"ok":true,"result":{"message_id":` + strconv.Itoa(id) + `,"date":0,"chat":{"id":-100505,"type":"group"},"text":"ok"}}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	messenger := tg.NewMessenger(testutil.NewMockTelegramBot(t, client), db)

	const chatID = int64(-100505)
	now := yekatTime(t, "2026-12-15 10:00")
	pendingStore := NewPendingStore()
	user := &models.User{ID: 7, Username: "denis"}

	// 1. "Напомни в 15:00" -> "Отмена" отменяет черновик и ничего не сохраняет.
	if !HandleDirectMessage(db, messenger, pendingStore, models.Message{
		ID: 1, Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup}, From: user,
		Text: "@our_bot Напомни в 15:00",
	}, "our_bot", true, now) {
		t.Fatal("expected NeedsText clarification to be handled")
	}
	promptID1 := nextID
	if !HandleDirectMessage(db, messenger, pendingStore, models.Message{
		ID: 2, Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup}, From: user,
		Text:           "Отмена",
		ReplyToMessage: &models.Message{ID: promptID1, Text: AskTextText},
	}, "our_bot", true, now.Add(time.Minute)) {
		t.Fatal("expected cancel reply to be handled")
	}
	if replies[len(replies)-1] != CancelledReminderText {
		t.Fatalf("cancel reply = %q, want %q", replies[len(replies)-1], CancelledReminderText)
	}
	if pending, _ := ListPending(db, chatID); len(pending) != 0 {
		t.Fatalf("expected 0 reminders after cancel, got %+v", pending)
	}

	// 2. "Напомни в 15:00" -> "@our_bot как дела?" НЕ создаёт напоминание и сбрасывает черновик.
	HandleDirectMessage(db, messenger, pendingStore, models.Message{
		ID: 3, Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup}, From: user,
		Text: "@our_bot Напомни в 15:00",
	}, "our_bot", true, now.Add(2*time.Minute))
	if HandleDirectMessage(db, messenger, pendingStore, models.Message{
		ID: 4, Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup}, From: user,
		Text: "@our_bot как дела?",
	}, "our_bot", true, now.Add(3*time.Minute)) {
		t.Fatal("expected '@our_bot как дела?' not to be hijacked by pending draft")
	}
	// После ухода в обычный диалог последующая реплика тоже не должна перехватываться.
	if HandleDirectMessage(db, messenger, pendingStore, models.Message{
		ID: 5, Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup}, From: user,
		Text:           "да вот работаю",
		ReplyToMessage: &models.Message{ID: 999, Text: "Норм, а ты?"},
	}, "our_bot", true, now.Add(4*time.Minute)) {
		t.Fatal("expected stale NeedsText draft to be cleared after unrelated @mention")
	}
	if pending, _ := ListPending(db, chatID); len(pending) != 0 {
		t.Fatalf("expected 0 reminders after unrelated mention, got %+v", pending)
	}

	// 3. Явный ответ на вопрос бота или "@our_bot про ..." всё ещё корректно завершает черновик.
	HandleDirectMessage(db, messenger, pendingStore, models.Message{
		ID: 6, Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup}, From: user,
		Text: "@our_bot Напомни в 15:00",
	}, "our_bot", true, now.Add(5*time.Minute))
	promptID3 := nextID
	if !HandleDirectMessage(db, messenger, pendingStore, models.Message{
		ID: 7, Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup}, From: user,
		Text:           "отмена рейса",
		ReplyToMessage: &models.Message{ID: promptID3, Text: AskTextText},
	}, "our_bot", true, now.Add(6*time.Minute)) {
		t.Fatal("expected genuine topic 'отмена рейса' to complete reminder")
	}
	pending, err := ListPending(db, chatID)
	if err != nil || len(pending) != 1 || pending[0].Text != "отмена рейса" {
		t.Fatalf("expected reminder 'отмена рейса', got %+v (err=%v)", pending, err)
	}

	// 4. Отмена работает и для NeedsTime черновика ("Напомни завтра про встречу" -> "Отмена").
	HandleDirectMessage(db, messenger, pendingStore, models.Message{
		ID: 8, Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup}, From: user,
		Text: "@our_bot Напомни завтра про встречу",
	}, "our_bot", true, now.Add(7*time.Minute))
	if !HandleDirectMessage(db, messenger, pendingStore, models.Message{
		ID: 9, Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup}, From: user,
		Text: "@our_bot отмена",
	}, "our_bot", true, now.Add(8*time.Minute)) {
		t.Fatal("expected '@our_bot отмена' to cancel NeedsTime draft")
	}
	if HandleDirectMessage(db, messenger, pendingStore, models.Message{
		ID: 10, Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup}, From: user,
		Text: "В 14:00",
	}, "our_bot", false, now.Add(9*time.Minute)) {
		t.Fatal("expected cancelled NeedsTime draft not to accept later 'В 14:00'")
	}
	if pending, _ := ListPending(db, chatID); len(pending) != 1 {
		t.Fatalf("expected still 1 reminder after NeedsTime cancel, got %+v", pending)
	}
}

func TestConcurrentFollowUpsCreateSingleReminderAndRestoreOnSendFailure(t *testing.T) {
	_, teardown := testutil.SetupTestEnvironment(t, false)
	t.Cleanup(teardown)
	db, err := storage.InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	const chatID = int64(-100506)
	now := yekatTime(t, "2026-12-15 10:00")
	user := &models.User{ID: 7, Username: "denis"}

	firstConfirmEntered := make(chan struct{})
	releaseFirstConfirm := make(chan struct{})
	var (
		mu              sync.Mutex
		confirmCalls    int
		failNextConfirm bool
	)
	client := &http.Client{Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot"}}`
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			text := r.FormValue("text")
			if strings.HasPrefix(text, "⏰ Напомню ") {
				mu.Lock()
				confirmCalls++
				callNum := confirmCalls
				shouldFail := failNextConfirm
				failNextConfirm = false
				mu.Unlock()
				if shouldFail {
					return &http.Response{
						StatusCode: http.StatusBadGateway,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader(`{"ok":false,"error_code":502,"description":"bad gateway"}`)),
						Request:    r,
					}, nil
				}
				if callNum == 1 {
					close(firstConfirmEntered)
					<-releaseFirstConfirm
				}
			}
			body = `{"ok":true,"result":{"message_id":55,"date":0,"chat":{"id":-100506,"type":"group"},"text":"ok"}}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	messenger := tg.NewMessenger(testutil.NewMockTelegramBot(t, client), db)
	pendingStore := NewPendingStore()

	// Создаём черновик: "Напомни завтра про встречу".
	HandleDirectMessage(db, messenger, pendingStore, models.Message{
		ID: 1, Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup}, From: user,
		Text: "@our_bot Напомни завтра про встречу",
	}, "our_bot", true, now)

	// Первое уточнение ("В 14:00") доходит до отправки подтверждения в Telegram и ждёт.
	done1 := make(chan bool, 1)
	go func() {
		done1 <- HandleDirectMessage(db, messenger, pendingStore, models.Message{
			ID: 2, Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup}, From: user,
			Text: "В 14:00",
		}, "our_bot", false, now.Add(time.Minute))
	}()

	<-firstConfirmEntered

	// Пока первое подтверждение ещё отправляется, приходит второе уточнение ("В 15:00").
	handled2 := HandleDirectMessage(db, messenger, pendingStore, models.Message{
		ID: 3, Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup}, From: user,
		Text: "В 15:00",
	}, "our_bot", false, now.Add(time.Minute))

	close(releaseFirstConfirm)
	handled1 := <-done1

	if !handled1 {
		t.Fatal("expected first follow-up to be handled")
	}
	if !handled2 {
		t.Fatal("expected second concurrent follow-up to be suppressed (handled without fallback)")
	}
	mu.Lock()
	gotConfirms := confirmCalls
	mu.Unlock()
	if gotConfirms != 1 {
		t.Fatalf("confirmCalls = %d, want 1", gotConfirms)
	}
	pending, err := ListPending(db, chatID)
	if err != nil || len(pending) != 1 {
		t.Fatalf("expected exactly 1 reminder after concurrent follow-ups, got %d: %+v (err=%v)", len(pending), pending, err)
	}
	if !pending[0].RemindAt.Equal(yekatTime(t, "2026-12-16 14:00")) {
		t.Fatalf("RemindAt = %s, want 2026-12-16 14:00", pending[0].RemindAt)
	}

	// Проверяем откат: если отправка подтверждения упала, черновик восстанавливается для повтора.
	HandleDirectMessage(db, messenger, pendingStore, models.Message{
		ID: 4, Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup}, From: user,
		Text: "@our_bot Напомни завтра про созвон",
	}, "our_bot", true, now.Add(2*time.Minute))

	mu.Lock()
	failNextConfirm = true
	mu.Unlock()
	HandleDirectMessage(db, messenger, pendingStore, models.Message{
		ID: 5, Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup}, From: user,
		Text: "В 14:00",
	}, "our_bot", false, now.Add(3*time.Minute))

	if pending, _ := ListPending(db, chatID); len(pending) != 1 {
		t.Fatalf("failed confirmation must roll back DB insert, got %d reminders", len(pending))
	}

	// Повторная попытка "В 15:00" должна подхватить восстановленный черновик.
	if !HandleDirectMessage(db, messenger, pendingStore, models.Message{
		ID: 6, Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup}, From: user,
		Text: "В 15:00",
	}, "our_bot", false, now.Add(4*time.Minute)) {
		t.Fatal("expected restored draft to accept retry follow-up 'В 15:00'")
	}
	pending, err = ListPending(db, chatID)
	if err != nil || len(pending) != 2 || !pending[1].RemindAt.Equal(yekatTime(t, "2026-12-16 15:00")) {
		t.Fatalf("expected 2nd reminder at 15:00 after retry, got %+v (err=%v)", pending, err)
	}
}

func TestBuildNotificationSanitizationAndFallback(t *testing.T) {
	now := yekatTime(t, "2026-12-20 14:00")
	r := Reminder{
		ID:          1,
		UserMention: "@denis",
		Text:        "калик",
		EventAt:     yekatTime(t, "2026-12-20 20:00"),
		RemindAt:    now,
	}
	base := FormatNotification(r, now)

	// Валидная фраза добавляется под базовым уведомлением; теги вырезаются.
	got := BuildNotification(context.Background(), r, now, func(context.Context, Reminder, time.Time) (string, error) {
		return "Угли сами себя не разогреют 🔥 [CMD: /giga] [SAVE: Денис — любит калик]", nil
	})
	want := base + "\nУгли сами себя не разогреют 🔥"
	if got != want {
		t.Fatalf("got = %q, want %q", got, want)
	}

	// Ошибка, пустой ответ, однобуквенный мусор ("У"), команда, промпт-утечка -> обычный FormatNotification.
	for _, tc := range []struct {
		name string
		raw  string
		err  error
	}{
		{name: "error", err: errors.New("503")},
		{name: "empty", raw: "   "},
		{name: "one_letter_garbage", raw: "У"},
		{name: "command", raw: "/giga"},
		{name: "tag_only", raw: "[CMD: /unh]"},
		{name: "prompt_leak", raw: "REMINDER RULE: do something"},
		{name: "too_long", raw: strings.Repeat("а", 150)},
		{name: "punctuation_only", raw: "...!!!"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := BuildNotification(context.Background(), r, now, func(context.Context, Reminder, time.Time) (string, error) {
				return tc.raw, tc.err
			})
			if got != base {
				t.Fatalf("got = %q, want fallback %q", got, base)
			}
		})
	}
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

	_, err = Save(db, Reminder{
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
	if err := ProcessDue(db, messenger, yekatTime(t, "2026-12-20 13:59"), nil); err != nil {
		t.Fatalf("before due: %v", err)
	}
	if len(sentTexts) != 0 {
		t.Fatalf("expected 0 messages before due, got %v", sentTexts)
	}

	// Первая попытка падает — запись не должна пометиться отправленной.
	if err := ProcessDue(db, messenger, yekatTime(t, "2026-12-20 14:00"), nil); err == nil {
		t.Fatal("expected first send attempt to fail")
	}
	pending, err := ListPending(db, chatID)
	if err != nil || len(pending) != 1 {
		t.Fatalf("expected 1 pending reminder after failed send, got %d (err=%v)", len(pending), err)
	}

	// Повторная попытка успешна.
	if err := ProcessDue(db, messenger, yekatTime(t, "2026-12-20 14:01"), nil); err != nil {
		t.Fatalf("retry send: %v", err)
	}
	wantText := "⏰ @denis, напоминаю: калик (сегодня в 20:00 Екб)"
	if len(sentTexts) != 1 || sentTexts[0] != wantText {
		t.Fatalf("sentTexts = %q, want [%q]", sentTexts, wantText)
	}

	// Повторный прогон не шлёт дубль.
	if err := ProcessDue(db, messenger, yekatTime(t, "2026-12-20 14:05"), nil); err != nil {
		t.Fatalf("after sent: %v", err)
	}
	if len(sentTexts) != 1 {
		t.Fatalf("expected no duplicate sends, got %q", sentTexts)
	}
}

func TestProcessDueDecoratedTimeoutDoesNotDelayOthers(t *testing.T) {
	_, teardown := testutil.SetupTestEnvironment(t, false)
	t.Cleanup(teardown)
	db, err := storage.InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	const chatID = int64(-100500)
	now := yekatTime(t, "2026-12-20 14:00")

	for _, text := range []string{"медленный калик", "быстрый чай"} {
		if _, err := Save(db, Reminder{
			ChatID:      chatID,
			UserID:      101,
			UserMention: "@denis",
			Text:        text,
			EventAt:     now,
			RemindAt:    now,
			CreatedAt:   now.Add(-time.Hour),
		}); err != nil {
			t.Fatalf("Save %q: %v", text, err)
		}
	}

	type delivered struct {
		text string
		at   time.Time
	}
	var (
		mu   sync.Mutex
		sent []delivered
	)
	client := &http.Client{Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot"}}`
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			mu.Lock()
			sent = append(sent, delivered{text: r.FormValue("text"), at: time.Now()})
			mu.Unlock()
			body = `{"ok":true,"result":{"message_id":42,"date":0,"chat":{"id":-100500,"type":"group"},"text":"ok"}}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	messenger := tg.NewMessenger(testutil.NewMockTelegramBot(t, client), db)

	const decorateTimeout = 200 * time.Millisecond
	start := time.Now()
	decorate := func(ctx context.Context, r Reminder, _ time.Time) (string, error) {
		if r.Text == "медленный калик" {
			<-ctx.Done()
			return "", ctx.Err()
		}
		return "Заваривай скорее! ☕", nil
	}

	if err := processDue(db, messenger, now, decorate, decorateTimeout); err != nil {
		t.Fatalf("processDue: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(sent) != 2 {
		t.Fatalf("expected 2 delivered reminders, got %d: %+v", len(sent), sent)
	}

	// Быстрое напоминание должно уйти первым, не дожидаясь таймаута медленного.
	if !strings.Contains(sent[0].text, "быстрый чай") || !strings.Contains(sent[0].text, "Заваривай скорее! ☕") {
		t.Fatalf("expected fast decorated reminder first, got %q", sent[0].text)
	}
	if sent[0].at.Sub(start) >= decorateTimeout {
		t.Fatalf("fast reminder was delayed by slow reminder (%v >= %v)", sent[0].at.Sub(start), decorateTimeout)
	}

	// Медленное напоминание после таймаута падает на обычный FormatNotification.
	wantSlow := "⏰ @denis, напоминаю: медленный калик"
	if sent[1].text != wantSlow {
		t.Fatalf("slow reminder = %q, want fallback %q", sent[1].text, wantSlow)
	}

	// Повторный прогон не шлёт дубли.
	if err := processDue(db, messenger, now.Add(time.Minute), decorate, decorateTimeout); err != nil {
		t.Fatalf("second processDue: %v", err)
	}
	if len(sent) != 2 {
		t.Fatalf("expected no duplicate sends, got %d", len(sent))
	}
}

func TestProcessDueSkipsReminderDeletedDuringDecoration(t *testing.T) {
	_, teardown := testutil.SetupTestEnvironment(t, false)
	t.Cleanup(teardown)
	db, err := storage.InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	const chatID = int64(-100501)
	now := yekatTime(t, "2026-12-20 14:00")
	id, err := Save(db, Reminder{
		ChatID:      chatID,
		UserID:      101,
		UserMention: "@denis",
		Text:        "калик",
		EventAt:     now,
		RemindAt:    now,
		CreatedAt:   now.Add(-time.Hour),
	})
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	var sendCount int
	client := &http.Client{Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot"}}`
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			sendCount++
			body = `{"ok":true,"result":{"message_id":42,"date":0,"chat":{"id":-100501,"type":"group"},"text":"ok"}}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	messenger := tg.NewMessenger(testutil.NewMockTelegramBot(t, client), db)

	// Имитируем удаление напоминания пользователем, пока Gemini придумывает фразу.
	decorate := func(context.Context, Reminder, time.Time) (string, error) {
		deleted, delErr := Delete(db, chatID, id)
		if delErr != nil || !deleted {
			t.Errorf("Delete during decoration: deleted=%v err=%v", deleted, delErr)
		}
		return "Пора собираться! 🔥", nil
	}

	if err := ProcessDue(db, messenger, now, decorate); err != nil {
		t.Fatalf("ProcessDue: %v", err)
	}
	if sendCount != 0 {
		t.Fatalf("cancelled reminder must not be sent, got %d Telegram sends", sendCount)
	}
}

func TestProcessDueNoDuplicateWhenMarkSentFails(t *testing.T) {
	_, teardown := testutil.SetupTestEnvironment(t, false)
	t.Cleanup(teardown)
	db, err := storage.InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	const chatID = int64(-100502)
	now := yekatTime(t, "2026-12-20 14:00")
	if _, err := Save(db, Reminder{
		ChatID:      chatID,
		UserID:      101,
		UserMention: "@denis",
		Text:        "созвон",
		EventAt:     now,
		RemindAt:    now,
		CreatedAt:   now.Add(-time.Hour),
	}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// Моделируем сбой SQLite при обновлении sent_at после успешной отправки в Telegram.
	if _, err := db.Exec(`
		CREATE TRIGGER fail_mark_sent BEFORE UPDATE ON reminders
		BEGIN
			SELECT RAISE(ABORT, 'simulated sqlite write failure');
		END;
	`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}

	var sendCount int
	client := &http.Client{Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot"}}`
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			sendCount++
			body = `{"ok":true,"result":{"message_id":77,"date":0,"chat":{"id":-100502,"type":"group"},"text":"ok"}}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	messenger := tg.NewMessenger(testutil.NewMockTelegramBot(t, client), db)

	// 1. Первый тик: Telegram доставлен, но UPDATE sent_at упал -> возвращается ошибка.
	if err := ProcessDue(db, messenger, now, nil); err == nil {
		t.Fatal("expected error when UPDATE sent_at fails")
	}
	if sendCount != 1 {
		t.Fatalf("sendCount = %d after first tick, want 1", sendCount)
	}

	// 2. Второй тик пока БД всё ещё не даёт обновить: дубль в Telegram НЕ отправляется.
	if err := ProcessDue(db, messenger, now.Add(30*time.Second), nil); err == nil {
		t.Fatal("expected error while SQLite trigger is still active")
	}
	if sendCount != 1 {
		t.Fatalf("sendCount = %d after second tick, must not send duplicate", sendCount)
	}

	// 3. БД восстановилась: следующий тик фиксирует sent_at без повторной отправки в Telegram.
	if _, err := db.Exec(`DROP TRIGGER fail_mark_sent`); err != nil {
		t.Fatalf("drop trigger: %v", err)
	}
	if err := ProcessDue(db, messenger, now.Add(time.Minute), nil); err != nil {
		t.Fatalf("expected recovery tick to persist sent_at, got err: %v", err)
	}
	if sendCount != 1 {
		t.Fatalf("sendCount = %d after recovery tick, want still 1", sendCount)
	}
	pending, err := ListPending(db, chatID)
	if err != nil || len(pending) != 0 {
		t.Fatalf("expected 0 pending reminders after recovery, got %d (err=%v)", len(pending), err)
	}
}

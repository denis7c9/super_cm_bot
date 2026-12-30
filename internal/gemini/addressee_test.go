package gemini

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/denis7c9/super_cm_bot/internal/testutil"
	telegram "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

func newAddresseeMockBot(t *testing.T, botID int64, sent *[]string, mu *sync.Mutex) *telegram.Bot {
	t.Helper()
	client := &http.Client{
		Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.HasSuffix(r.URL.Path, "/getMe") {
				body := `{"ok":true,"result":{"id":9000,"is_bot":true,"first_name":"SuperBot","username":"super_cum_lovers_bot"}}`
				_ = botID
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(body)),
					Request:    r,
				}, nil
			}
			if strings.HasSuffix(r.URL.Path, "/sendMessage") {
				if mu != nil && sent != nil {
					text := r.FormValue("text")
					mu.Lock()
					*sent = append(*sent, text)
					mu.Unlock()
				}
				body := `{"ok":true,"result":{"message_id":777,"date":0,"chat":{"id":-100,"type":"supergroup"},"text":"ok"}}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(body)),
					Request:    r,
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"ok":true,"result":true}`)),
				Request:    r,
			}, nil
		}),
	}
	return testutil.NewMockTelegramBot(t, client)
}

func TestGeminiAddressee_ProdExampleIntentionalSilenceAndNoSideEffects(t *testing.T) {
	db := setupGeminiDB(t)
	const (
		chatID = int64(-100500)
		botID  = int64(9000)
	)
	now := time.Date(2026, time.December, 30, 18, 0, 0, 0, time.UTC)

	var (
		mu         sync.Mutex
		sent       []string
		promptBody string
		llmCalls   atomic.Int32
		autoCmds   atomic.Int32
		llmDone    = make(chan struct{}, 4)
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		llmCalls.Add(1)
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		promptBody = string(body)
		mu.Unlock()

		// Simulate intentional silence plus hallucinated side-effect tags:
		// none of them may execute or leak to Telegram.
		reply := "[NO_REPLY] [SAVE: Denis — любит апдейты] [CMD: /giga] [REMIND: 2027-01-01 10:00 тест]"
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{map[string]any{
				"finishReason": "STOP",
				"content":      map[string]any{"parts": []any{map[string]any{"text": reply}}},
			}},
		})
		llmDone <- struct{}{}
	}))
	defer server.Close()

	mockBot := newAddresseeMockBot(t, botID, &sent, &mu)
	agent := NewAgentWithConfig(Config{
		DB:             db,
		Bot:            mockBot,
		SelfID:         botID,
		BotUsername:    "super_cum_lovers_bot",
		Client:         server.Client(),
		APIKey:         "test-key",
		APIBaseURL:     server.URL,
		Model:          "gemini-4-hydrogen",
		FallbackModels: []string{"gemini-3.8-flash"},
		Now:            func() time.Time { return now },
		ResponseDelay:  func() time.Duration { return 0 },
		AutoCommandHandler: func(_ models.Message, _ string) bool {
			autoCmds.Add(1)
			return true
		},
	})

	msg := models.Message{
		ID:   202,
		Date: int(now.Unix()),
		Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
		From: &models.User{ID: 2, FirstName: "Андрюхич"},
		Text: "Радуешь апдейтами, мужик!",
		ReplyToMessage: &models.Message{
			ID:   201,
			Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
			From: &models.User{ID: 1, FirstName: "Denis"},
			Text: "/pen@super_cum_lovers_bot",
		},
	}

	if err := agent.respond(msg, false); err != nil {
		t.Fatalf("respond returned error on intentional [NO_REPLY]: %v", err)
	}
	if llmCalls.Load() != 1 {
		t.Fatalf("llmCalls = %d, want 1 (no retries/fallbacks on [NO_REPLY])", llmCalls.Load())
	}
	if autoCmds.Load() != 0 {
		t.Fatalf("autoCmds = %d, want 0", autoCmds.Load())
	}

	mu.Lock()
	gotSent := append([]string(nil), sent...)
	gotPrompt := promptBody
	mu.Unlock()
	if len(gotSent) != 0 {
		t.Fatalf("expected no Telegram message on [NO_REPLY], got %q", gotSent)
	}
	for _, want := range []string{
		"ADDRESSEE RULE (INDIRECT HUMAN REPLY)",
		"Addressing: indirect message — Андрюхич is replying to Denis (NOT to you, bot).",
		"Denis: /pen@super_cum_lovers_bot",
	} {
		if !strings.Contains(gotPrompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, gotPrompt)
		}
	}

	// Ensure no fake memory, facts, or reminders were persisted.
	var memCount, factCount, remCount int
	_ = db.QueryRow(`SELECT COUNT(*) FROM gemini_memories WHERE chat_id = ?`, chatID).Scan(&memCount)
	_ = db.QueryRow(`SELECT COUNT(*) FROM gemini_user_facts WHERE chat_id = ?`, chatID).Scan(&factCount)
	_ = db.QueryRow(`SELECT COUNT(*) FROM reminders WHERE chat_id = ?`, chatID).Scan(&remCount)
	if memCount != 0 || factCount != 0 || remCount != 0 {
		t.Fatalf("expected zero side effects, got mem=%d facts=%d reminders=%d", memCount, factCount, remCount)
	}

	// Drain the first direct respond() call notification.
	<-llmDone
	// Verify cooldown is preserved after intentional [NO_REPLY] via TryRespond.
	if !agent.TryRespond(models.Update{Message: &msg}, chatID) {
		t.Fatal("first TryRespond should schedule")
	}
	select {
	case <-llmDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for TryRespond [NO_REPLY]")
	}
	time.Sleep(50 * time.Millisecond)
	nextMsg := models.Message{
		ID:   203,
		Date: int(now.Unix()),
		Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
		From: &models.User{ID: 3, FirstName: "Иван"},
		Text: "Всем привет",
	}
	if agent.TryRespond(models.Update{Message: &nextMsg}, chatID) {
		t.Fatal("cooldown must be preserved after intentional [NO_REPLY]")
	}
}

func TestGeminiAddressee_SidelineCommentDirectReplyAndExplicitMention(t *testing.T) {
	now := time.Date(2026, time.December, 30, 18, 0, 0, 0, time.UTC)
	const (
		chatID = int64(-100501)
		botID  = int64(9000)
	)

	t.Run("sideline_comment_on_indirect_reply_is_allowed_and_strips_leaked_token", func(t *testing.T) {
		db := setupGeminiDB(t)
		var (
			mu   sync.Mutex
			sent []string
		)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"О, Denis сегодня в ударе 😎 [NO_REPLY]"}]}}]}`))
		}))
		defer server.Close()

		agent := NewAgentWithConfig(Config{
			DB:          db,
			Bot:         newAddresseeMockBot(t, botID, &sent, &mu),
			SelfID:      botID,
			BotUsername: "super_cum_lovers_bot",
			Client:      server.Client(),
			APIKey:      "test-key",
			APIBaseURL:  server.URL,
			Model:       "gemini-4-hydrogen",
			Now:         func() time.Time { return now },
		})

		msg := models.Message{
			ID:   302,
			Date: int(now.Unix()),
			Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
			From: &models.User{ID: 2, FirstName: "Андрюхич"},
			Text: "Радуешь апдейтами, мужик!",
			ReplyToMessage: &models.Message{
				ID:   301,
				Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
				From: &models.User{ID: 1, FirstName: "Denis"},
				Text: "/pen@super_cum_lovers_bot",
			},
		}
		if err := agent.respond(msg, false); err != nil {
			t.Fatalf("respond error: %v", err)
		}
		mu.Lock()
		got := append([]string(nil), sent...)
		mu.Unlock()
		if len(got) != 1 || got[0] != "О, Denis сегодня в ударе 😎" {
			t.Fatalf("sent = %q, want sideline comment without [NO_REPLY]", got)
		}
	})

	t.Run("direct_reply_to_bot_and_explicit_mention_keep_direct_behavior", func(t *testing.T) {
		db := setupGeminiDB(t)
		var (
			mu      sync.Mutex
			prompts []string
			sent    []string
			replyTx string
		)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			prompts = append(prompts, string(body))
			txt := replyTx
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []any{map[string]any{
					"finishReason": "STOP",
					"content":      map[string]any{"parts": []any{map[string]any{"text": txt}}},
				}},
			})
		}))
		defer server.Close()

		agent := NewAgentWithConfig(Config{
			DB:          db,
			Bot:         newAddresseeMockBot(t, botID, &sent, &mu),
			SelfID:      botID,
			BotUsername: "super_cum_lovers_bot",
			Client:      server.Client(),
			APIKey:      "test-key",
			APIBaseURL:  server.URL,
			Model:       "gemini-4-hydrogen",
			Now:         func() time.Time { return now },
		})

		// 1. Direct reply to bot -> direct prompt; hallucinated [NO_REPLY] must NOT silently succeed.
		mu.Lock()
		replyTx = "[NO_REPLY]"
		mu.Unlock()
		replyToBot := models.Message{
			ID:   402,
			Date: int(now.Unix()),
			Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
			From: &models.User{ID: 2, FirstName: "Андрюхич"},
			Text: "Спасибо!",
			ReplyToMessage: &models.Message{
				ID:   401,
				Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
				From: &models.User{ID: botID, FirstName: "SuperBot", IsBot: true},
				Text: "Всегда пожалуйста",
			},
		}
		if err := agent.respond(replyToBot, true); err == nil {
			t.Fatal("expected error when direct reply returns only [NO_REPLY]")
		}

		// 2. Explicit @bot mention while quoting another human -> direct prompt with REQUEST & QUOTE RULE.
		mu.Lock()
		replyTx = "Класс — ананас!"
		mu.Unlock()
		mentionWithQuote := models.Message{
			ID:   404,
			Date: int(now.Unix()),
			Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
			From: &models.User{ID: 2, FirstName: "Андрюхич"},
			Text: "@super_cum_lovers_bot Рифма",
			ReplyToMessage: &models.Message{
				ID:   403,
				Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
				From: &models.User{ID: 1, FirstName: "Denis"},
				Text: "Вот это класс",
			},
		}
		if err := agent.respond(mentionWithQuote, true); err != nil {
			t.Fatalf("direct mention with quote error: %v", err)
		}

		mu.Lock()
		gotPrompts := append([]string(nil), prompts...)
		gotSent := append([]string(nil), sent...)
		mu.Unlock()

		if len(gotSent) != 1 || gotSent[0] != "Класс — ананас!" {
			t.Fatalf("sent = %q, want only direct mention answer", gotSent)
		}
		if !strings.Contains(gotPrompts[0], "Addressing: direct reply to your (bot) message.") ||
			strings.Contains(gotPrompts[0], "ADDRESSEE RULE (INDIRECT HUMAN REPLY)") {
			t.Fatalf("unexpected direct reply prompt:\n%s", gotPrompts[0])
		}
		if !strings.Contains(gotPrompts[1], "Addressing: directly addressed to you (bot) via mention while quoting another member (Denis).") ||
			strings.Contains(gotPrompts[1], "ADDRESSEE RULE (INDIRECT HUMAN REPLY)") {
			t.Fatalf("unexpected direct mention-with-quote prompt:\n%s", gotPrompts[1])
		}
	})

	t.Run("consecutive_messages_from_same_sender_preserve_reply_metadata", func(t *testing.T) {
		db := setupGeminiDB(t)
		var (
			mu         sync.Mutex
			promptBody string
			done       = make(chan struct{}, 1)
		)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			promptBody = string(body)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"[NO_REPLY]"}]}}]}`))
			select {
			case done <- struct{}{}:
			default:
			}
		}))
		defer server.Close()

		agent := NewAgentWithConfig(Config{
			DB:            db,
			SelfID:        botID,
			BotUsername:   "super_cum_lovers_bot",
			Client:        server.Client(),
			APIKey:        "test-key",
			APIBaseURL:    server.URL,
			Model:         "gemini-4-hydrogen",
			Now:           func() time.Time { return now },
			ResponseDelay: func() time.Duration { return 30 * time.Millisecond },
		})

		first := models.Message{
			ID:   501,
			Date: int(now.Unix()),
			Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
			From: &models.User{ID: 2, FirstName: "Андрюхич"},
			Text: "Радуешь апдейтами, мужик!",
			ReplyToMessage: &models.Message{
				ID:   500,
				Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
				From: &models.User{ID: 1, FirstName: "Denis"},
				Text: "/pen@super_cum_lovers_bot",
			},
		}
		second := models.Message{
			ID:   502,
			Date: int(now.Unix()),
			Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
			From: &models.User{ID: 2, FirstName: "Андрюхич"},
			Text: "И вообще красава",
		}
		if !agent.TryRespond(models.Update{Message: &first}, chatID) || !agent.TryRespond(models.Update{Message: &second}, chatID) {
			t.Fatal("expected both messages to be queued")
		}
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for combined LLM call")
		}

		mu.Lock()
		gotPrompt := promptBody
		mu.Unlock()
		if !strings.Contains(gotPrompt, "Addressing: indirect message — Андрюхич is replying to Denis (NOT to you, bot).") ||
			!strings.Contains(gotPrompt, "И вообще красава") {
			t.Fatalf("combined prompt lost reply metadata:\n%s", gotPrompt)
		}
	})
}

func TestGeminiAddressee_SameGeminiReplyTarget(t *testing.T) {
	denis := &models.User{ID: 1, FirstName: "Denis", Username: "denis"}
	maxim := &models.User{ID: 3, FirstName: "Максим", Username: "maxim"}
	unknownDenis := &models.User{FirstName: "Denis"}
	unknownMaxim := &models.User{FirstName: "Максим"}
	usernameA := &models.User{Username: "Denis"}
	usernameB := &models.User{Username: "denis"}

	cases := []struct {
		name   string
		first  *models.Message
		second *models.Message
		want   bool
	}{
		{
			name:   "same_id_and_same_author",
			first:  &models.Message{ID: 10, Chat: models.Chat{ID: -100}, From: denis},
			second: &models.Message{ID: 10, Chat: models.Chat{ID: -100}, From: denis},
			want:   true,
		},
		{
			name:   "same_id_and_same_author_with_omitted_chat_id",
			first:  &models.Message{ID: 10, From: denis},
			second: &models.Message{ID: 10, Chat: models.Chat{ID: -100}, From: denis},
			want:   true,
		},
		{
			name:   "different_id_different_author",
			first:  &models.Message{ID: 1, From: denis},
			second: &models.Message{ID: 3, From: maxim},
			want:   false,
		},
		{
			name:   "different_id_same_author",
			first:  &models.Message{ID: 1, From: denis},
			second: &models.Message{ID: 2, From: denis},
			want:   false,
		},
		{
			name:   "same_id_different_author",
			first:  &models.Message{ID: 10, From: denis},
			second: &models.Message{ID: 10, From: maxim},
			want:   false,
		},
		{
			name:   "same_id_different_chat",
			first:  &models.Message{ID: 10, Chat: models.Chat{ID: -100}, From: denis},
			second: &models.Message{ID: 10, Chat: models.Chat{ID: -200}, From: denis},
			want:   false,
		},
		{
			name:   "both_message_ids_unknown",
			first:  &models.Message{ID: 0, From: denis},
			second: &models.Message{ID: 0, From: denis},
			want:   false,
		},
		{
			name:   "one_message_id_unknown",
			first:  &models.Message{ID: 10, From: denis},
			second: &models.Message{ID: 0, From: denis},
			want:   false,
		},
		{
			name:   "same_id_both_authors_nil",
			first:  &models.Message{ID: 10},
			second: &models.Message{ID: 10},
			want:   false,
		},
		{
			name:   "same_id_one_author_unknown_id",
			first:  &models.Message{ID: 10, From: denis},
			second: &models.Message{ID: 10, From: unknownDenis},
			want:   false,
		},
		{
			name:   "same_id_both_authors_unknown_id_no_username",
			first:  &models.Message{ID: 10, From: unknownDenis},
			second: &models.Message{ID: 10, From: unknownMaxim},
			want:   false,
		},
		{
			name:   "same_id_both_authors_unknown_id_same_username",
			first:  &models.Message{ID: 10, From: usernameA},
			second: &models.Message{ID: 10, From: usernameB},
			want:   true,
		},
		{
			name:   "nil_reply_message",
			first:  nil,
			second: &models.Message{ID: 10, From: denis},
			want:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := sameGeminiReplyTarget(tc.first, tc.second); got != tc.want {
				t.Fatalf("sameGeminiReplyTarget() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestGeminiAddressee_TryRespondPendingReplies(t *testing.T) {
	now := time.Date(2026, time.December, 30, 18, 0, 0, 0, time.UTC)
	const (
		chatID = int64(-100502)
		botID  = int64(9000)
	)
	sender := &models.User{ID: 2, FirstName: "Андрюхич"}
	denis := &models.User{ID: 1, FirstName: "Denis"}
	maxim := &models.User{ID: 3, FirstName: "Максим"}

	cases := []struct {
		name          string
		first         models.Message
		second        models.Message
		llmReply      string
		wantInPrompt  []string
		wantNotPrompt []string
		wantSentCount int
	}{
		{
			name: "different_explicit_quotes_keep_only_latest_with_addressee",
			first: models.Message{
				ID:   10,
				Date: int(now.Unix()),
				Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
				From: sender,
				Text: "Радуешь апдейтами, мужик!",
				ReplyToMessage: &models.Message{
					ID:   1,
					From: denis,
					Text: "/pen@super_cum_lovers_bot",
				},
			},
			second: models.Message{
				ID:   11,
				Date: int(now.Unix()),
				Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
				From: sender,
				Text: "А ты когда на каток?",
				ReplyToMessage: &models.Message{
					ID:   3,
					From: maxim,
					Text: "Иду гулять",
				},
			},
			wantInPrompt: []string{
				"Addressing: indirect message — Андрюхич is replying to Максим (NOT to you, bot).",
				"Максим: Иду гулять",
				"А ты когда на каток?",
			},
			wantNotPrompt: []string{
				"Радуешь апдейтами, мужик!",
				"replying to Denis",
				"/pen@super_cum_lovers_bot",
			},
		},
		{
			name: "same_author_different_reply_id_keeps_only_latest",
			first: models.Message{
				ID:   20,
				Date: int(now.Unix()),
				Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
				From: sender,
				Text: "Первая реплика Денису",
				ReplyToMessage: &models.Message{
					ID:   101,
					From: denis,
					Text: "Первое сообщение",
				},
			},
			second: models.Message{
				ID:   21,
				Date: int(now.Unix()),
				Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
				From: sender,
				Text: "Вторая реплика Денису",
				ReplyToMessage: &models.Message{
					ID:   102,
					From: denis,
					Text: "Второе сообщение",
				},
			},
			wantInPrompt: []string{
				"Addressing: indirect message — Андрюхич is replying to Denis (NOT to you, bot).",
				"Denis: Второе сообщение",
				"Вторая реплика Денису",
			},
			wantNotPrompt: []string{
				"Первая реплика Денису",
				"Первое сообщение",
			},
		},
		{
			name: "unknown_reply_id_does_not_merge_even_for_same_author",
			first: models.Message{
				ID:   30,
				Date: int(now.Unix()),
				Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
				From: sender,
				Text: "Сначала без ID",
				ReplyToMessage: &models.Message{
					ID:   0,
					From: denis,
					Text: "Старое сообщение",
				},
			},
			second: models.Message{
				ID:   31,
				Date: int(now.Unix()),
				Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
				From: sender,
				Text: "Потом тоже без ID",
				ReplyToMessage: &models.Message{
					ID:   0,
					From: denis,
					Text: "Новое сообщение",
				},
			},
			wantInPrompt: []string{
				"Addressing: indirect message — Андрюхич is replying to Denis (NOT to you, bot).",
				"Denis: Новое сообщение",
				"Потом тоже без ID",
			},
			wantNotPrompt: []string{
				"Сначала без ID",
				"Старое сообщение",
			},
		},
		{
			name: "unquoted_message_then_explicit_quote_keeps_only_quoted_latest",
			first: models.Message{
				ID:   40,
				Date: int(now.Unix()),
				Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
				From: sender,
				Text: "Независимая мысль в чат",
			},
			second: models.Message{
				ID:   41,
				Date: int(now.Unix()),
				Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
				From: sender,
				Text: "А ты когда на каток?",
				ReplyToMessage: &models.Message{
					ID:   3,
					From: maxim,
					Text: "Иду гулять",
				},
			},
			wantInPrompt: []string{
				"Addressing: indirect message — Андрюхич is replying to Максим (NOT to you, bot).",
				"Максим: Иду гулять",
				"А ты когда на каток?",
			},
			wantNotPrompt: []string{
				"Независимая мысль в чат",
			},
		},
		{
			name: "quoted_message_then_unquoted_continuation_keeps_merge_and_addressee",
			first: models.Message{
				ID:   50,
				Date: int(now.Unix()),
				Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
				From: sender,
				Text: "Радуешь апдейтами, мужик!",
				ReplyToMessage: &models.Message{
					ID:   1,
					From: denis,
					Text: "/pen@super_cum_lovers_bot",
				},
			},
			second: models.Message{
				ID:   51,
				Date: int(now.Unix()),
				Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
				From: sender,
				Text: "И вообще красава",
			},
			wantInPrompt: []string{
				"Addressing: indirect message — Андрюхич is replying to Denis (NOT to you, bot).",
				"Радуешь апдейтами, мужик!",
				"И вообще красава",
			},
		},
		{
			name: "same_explicit_quote_merges_and_keeps_addressee",
			first: models.Message{
				ID:   60,
				Date: int(now.Unix()),
				Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
				From: sender,
				Text: "Радуешь апдейтами,",
				ReplyToMessage: &models.Message{
					ID:   1,
					From: denis,
					Text: "/pen@super_cum_lovers_bot",
				},
			},
			second: models.Message{
				ID:   61,
				Date: int(now.Unix()),
				Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
				From: sender,
				Text: "мужик!",
				ReplyToMessage: &models.Message{
					ID:   1,
					From: denis,
					Text: "/pen@super_cum_lovers_bot",
				},
			},
			wantInPrompt: []string{
				"Addressing: indirect message — Андрюхич is replying to Denis (NOT to you, bot).",
				"Радуешь апдейтами,\\nмужик!",
			},
		},
		{
			name: "plain_messages_without_quotes_merge_as_before",
			first: models.Message{
				ID:   70,
				Date: int(now.Unix()),
				Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
				From: sender,
				Text: "Первая часть",
			},
			second: models.Message{
				ID:   71,
				Date: int(now.Unix()),
				Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
				From: sender,
				Text: "Вторая часть",
			},
			llmReply: "Окей, понял!",
			wantInPrompt: []string{
				"Первая часть\\nВторая часть",
			},
			wantNotPrompt: []string{
				"ADDRESSEE RULE (INDIRECT HUMAN REPLY)",
				"Addressing:",
			},
			wantSentCount: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := setupGeminiDB(t)
			var (
				mu         sync.Mutex
				sent       []string
				promptBody string
				llmCalls   atomic.Int32
				done       = make(chan struct{}, 2)
			)
			replyText := tc.llmReply
			if replyText == "" {
				replyText = "[NO_REPLY]"
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				llmCalls.Add(1)
				body, _ := io.ReadAll(r.Body)
				mu.Lock()
				promptBody = string(body)
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"candidates": []any{map[string]any{
						"finishReason": "STOP",
						"content":      map[string]any{"parts": []any{map[string]any{"text": replyText}}},
					}},
				})
				done <- struct{}{}
			}))
			defer server.Close()

			agent := NewAgentWithConfig(Config{
				DB:            db,
				Bot:           newAddresseeMockBot(t, botID, &sent, &mu),
				SelfID:        botID,
				BotUsername:   "super_cum_lovers_bot",
				Client:        server.Client(),
				APIKey:        "test-key",
				APIBaseURL:    server.URL,
				Model:         "gemini-4-hydrogen",
				Now:           func() time.Time { return now },
				ResponseDelay: func() time.Duration { return 30 * time.Millisecond },
			})

			first := tc.first
			second := tc.second
			if !agent.TryRespond(models.Update{Message: &first}, chatID) ||
				!agent.TryRespond(models.Update{Message: &second}, chatID) {
				t.Fatal("expected both messages to be accepted by TryRespond")
			}

			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for LLM call")
			}
			// Give any stray goroutine a brief moment to prove only one request fires.
			time.Sleep(50 * time.Millisecond)

			if got := llmCalls.Load(); got != 1 {
				t.Fatalf("llmCalls = %d, want 1", got)
			}

			mu.Lock()
			gotPrompt := promptBody
			gotSent := append([]string(nil), sent...)
			mu.Unlock()

			for _, want := range tc.wantInPrompt {
				if !strings.Contains(gotPrompt, want) {
					t.Fatalf("prompt missing %q:\n%s", want, gotPrompt)
				}
			}
			for _, forbid := range tc.wantNotPrompt {
				if strings.Contains(gotPrompt, forbid) {
					t.Fatalf("prompt unexpectedly contained %q:\n%s", forbid, gotPrompt)
				}
			}
			if len(gotSent) != tc.wantSentCount {
				t.Fatalf("sent count = %d (%q), want %d", len(gotSent), gotSent, tc.wantSentCount)
			}

			// Cooldown must remain active after the replaced/combined response finishes.
			followup := models.Message{
				ID:   tc.second.ID + 100,
				Date: int(now.Unix()),
				Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
				From: maxim,
				Text: "Проверка кулдауна",
			}
			if agent.TryRespond(models.Update{Message: &followup}, chatID) {
				t.Fatal("cooldown must be preserved after TryRespond completes")
			}
		})
	}
}

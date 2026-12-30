package router

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/denis7c9/super_cm_bot/internal/game"
	"github.com/denis7c9/super_cm_bot/internal/gemini"
	"github.com/denis7c9/super_cm_bot/internal/storage"
	"github.com/denis7c9/super_cm_bot/internal/testutil"
	"github.com/denis7c9/super_cm_bot/internal/tg"
	"github.com/go-telegram/bot/models"
)

func TestContainsBotMention(t *testing.T) {
	cases := []struct {
		text string
		self string
		want bool
	}{
		{"@super_cum_lovers_bot Рифма", "super_cum_lovers_bot", true},
		{"Привет, @Super_Cum_Lovers_Bot!", "super_cum_lovers_bot", true},
		{"@super_cum_lovers_bot_2 привет", "super_cum_lovers_bot", false},
		{"foo@super_cum_lovers_bot", "super_cum_lovers_bot", false},
		{"просто текст", "super_cum_lovers_bot", false},
		{"@super_cum_lovers_bot", "", false},
	}
	for _, tc := range cases {
		if got := containsBotMention(tc.text, tc.self); got != tc.want {
			t.Errorf("containsBotMention(%q, %q) = %v, want %v", tc.text, tc.self, got, tc.want)
		}
	}
}

func TestRouter_QuotedBotMentionDoesNotTriggerDirectReply(t *testing.T) {
	_, teardown := testutil.SetupTestEnvironment(t, false)
	defer teardown()
	db, err := storage.InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	defer func() { _ = db.Close() }()

	const (
		chatID = int64(-100700)
		botID  = int64(9000)
	)
	now := time.Now()

	var (
		mu      sync.Mutex
		prompts []string
		gotCall = make(chan struct{}, 4)
	)
	llmServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		prompts = append(prompts, string(body))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{map[string]any{
				"finishReason": "STOP",
				"content":      map[string]any{"parts": []any{map[string]any{"text": "[NO_REPLY]"}}},
			}},
		})
		gotCall <- struct{}{}
	}))
	defer llmServer.Close()

	tgClient := &http.Client{
		Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.HasSuffix(r.URL.Path, "/getMe") {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"ok":true,"result":{"id":9000,"is_bot":true,"first_name":"SuperBot","username":"super_cum_lovers_bot"}}`)),
					Request:    r,
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewReader([]byte(`{"ok":true,"result":{"message_id":1,"date":0,"chat":{"id":-100700,"type":"supergroup"},"text":"ok"}}`))),
				Request:    r,
			}, nil
		}),
	}
	mockBot := testutil.NewMockTelegramBot(t, tgClient)
	messenger := tg.NewMessenger(mockBot, db)
	gameSvc := game.NewService(db, messenger, time.Hour)
	agent := gemini.NewAgentWithConfig(gemini.Config{
		DB:            db,
		Bot:           mockBot,
		SelfID:        botID,
		BotUsername:   "super_cum_lovers_bot",
		Client:        llmServer.Client(),
		APIKey:        "test-key",
		APIBaseURL:    llmServer.URL,
		Model:         "gemini-4-hydrogen",
		Now:           func() time.Time { return now },
		ResponseDelay: func() time.Duration { return 0 },
	})
	r := New(Config{
		DB:           db,
		Messenger:    messenger,
		ChatID:       chatID,
		SelfID:       botID,
		SelfUsername: "super_cum_lovers_bot",
		Game:         gameSvc,
		Gemini:       agent,
		Now:          func() time.Time { return now },
	})

	// Prod v1.0.6 case: quote contains /pen@super_cum_lovers_bot, new message is addressed to Denis.
	r.HandleUpdate(context.Background(), mockBot, &models.Update{
		Message: &models.Message{
			ID:   2,
			Date: int(now.Unix()),
			Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
			From: &models.User{ID: 2, FirstName: "Андрюхич"},
			Text: "Радуешь апдейтами, мужик!",
			ReplyToMessage: &models.Message{
				ID:   1,
				Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
				From: &models.User{ID: 1, FirstName: "Denis"},
				Text: "/pen@super_cum_lovers_bot",
			},
		},
	})
	select {
	case <-gotCall:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for indirect LLM call")
	}

	mu.Lock()
	firstPrompt := prompts[0]
	mu.Unlock()
	if !strings.Contains(firstPrompt, "ADDRESSEE RULE (INDIRECT HUMAN REPLY)") {
		t.Fatalf("quoted @bot mention must stay indirect, got prompt:\n%s", firstPrompt)
	}

	// Explicit mention in current message while quoting Denis -> direct mode.
	r.HandleUpdate(context.Background(), mockBot, &models.Update{
		Message: &models.Message{
			ID:   3,
			Date: int(now.Unix()),
			Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
			From: &models.User{ID: 2, FirstName: "Андрюхич"},
			Text: "@super_cum_lovers_bot Рифма",
			ReplyToMessage: &models.Message{
				ID:   1,
				Chat: models.Chat{ID: chatID, Type: models.ChatTypeSupergroup},
				From: &models.User{ID: 1, FirstName: "Denis"},
				Text: "/pen@super_cum_lovers_bot",
			},
		},
	})
	select {
	case <-gotCall:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for direct LLM call")
	}

	mu.Lock()
	secondPrompt := prompts[1]
	mu.Unlock()
	if strings.Contains(secondPrompt, "ADDRESSEE RULE (INDIRECT HUMAN REPLY)") {
		t.Fatalf("explicit mention with quote must be direct, got prompt:\n%s", secondPrompt)
	}

	// SelfID == 0 must not falsely match ReplyToMessage.From.ID == 0 as a reply to bot.
	zeroReply := &models.Message{
		ID: 4,
		ReplyToMessage: &models.Message{
			ID:   1,
			From: &models.User{ID: 0, FirstName: "Anon"},
			Text: "hi",
		},
	}
	if isDirectReplyToBot(zeroReply, 0) {
		t.Fatal("selfID == 0 must never match ReplyToMessage.From.ID == 0")
	}
	if !isDirectReplyToBot(&models.Message{ReplyToMessage: &models.Message{From: &models.User{ID: botID}}}, botID) {
		t.Fatal("matching selfID must be recognized as a direct reply to bot")
	}
}

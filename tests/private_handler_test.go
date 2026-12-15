package tests

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/denis1011101/super_cm_bot/app/handlers"
	"github.com/go-telegram/bot/models"
)

func TestHandlePrivateMessageRepliesWithStub(t *testing.T) {
	texts := make(chan string, 4)
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot"}}`
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			texts <- r.FormValue("text")
			body = `{"ok":true,"result":{"message_id":1,"date":0,"chat":{"id":555,"type":"private"},"text":"ok"}}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	bot := newMockTelegramBot(t, client)

	private := models.Chat{ID: 555, Type: models.ChatTypePrivate}
	user := &models.User{ID: 555}
	handlers.HandlePrivateMessage(models.Update{Message: &models.Message{ID: 7, Chat: private, From: user, Text: "эй бандит"}}, bot)
	handlers.HandlePrivateMessage(models.Update{Message: &models.Message{ID: 8, Chat: private, From: user, Text: "/pen"}}, bot)

	for i := 0; i < 2; i++ {
		select {
		case got := <-texts:
			if got != handlers.PrivateChatStub {
				t.Fatalf("reply = %q, want %q", got, handlers.PrivateChatStub)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("expected %d stub replies, got %d", 2, i)
		}
	}

	// Группы и боты не получают заглушку.
	group := models.Chat{ID: -1, Type: models.ChatTypeGroup}
	handlers.HandlePrivateMessage(models.Update{Message: &models.Message{ID: 9, Chat: group, From: user, Text: "привет"}}, bot)
	handlers.HandlePrivateMessage(models.Update{Message: &models.Message{ID: 10, Chat: private, From: &models.User{ID: 1, IsBot: true}, Text: "привет"}}, bot)
	select {
	case got := <-texts:
		t.Fatalf("unexpected reply %q", got)
	case <-time.After(300 * time.Millisecond):
	}
}

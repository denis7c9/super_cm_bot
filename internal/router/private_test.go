package router_test

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/router"
	"github.com/denis1011101/super_cm_bot/internal/testutil"
	"github.com/denis1011101/super_cm_bot/internal/tg"
	"github.com/go-telegram/bot/models"
)

func TestHandlePrivateMessageRepliesWithStub(t *testing.T) {
	texts := make(chan string, 4)
	client := &http.Client{Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot"}}`
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			texts <- r.FormValue("text")
			body = `{"ok":true,"result":{"message_id":1,"date":0,"chat":{"id":555,"type":"private"},"text":"ok"}}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	messenger := tg.NewMessenger(testutil.NewMockTelegramBot(t, client), nil)

	private := models.Chat{ID: 555, Type: models.ChatTypePrivate}
	user := &models.User{ID: 555}
	router.HandlePrivateMessage(models.Update{Message: &models.Message{ID: 7, Chat: private, From: user, Text: "эй бандит"}}, messenger)
	router.HandlePrivateMessage(models.Update{Message: &models.Message{ID: 8, Chat: private, From: user, Text: "/pen"}}, messenger)

	for i := 0; i < 2; i++ {
		select {
		case got := <-texts:
			if got != router.PrivateChatStub {
				t.Fatalf("reply = %q, want %q", got, router.PrivateChatStub)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("expected %d stub replies, got %d", 2, i)
		}
	}

	// Группы и боты не получают заглушку.
	group := models.Chat{ID: -1, Type: models.ChatTypeGroup}
	router.HandlePrivateMessage(models.Update{Message: &models.Message{ID: 9, Chat: group, From: user, Text: "привет"}}, messenger)
	router.HandlePrivateMessage(models.Update{Message: &models.Message{ID: 10, Chat: private, From: &models.User{ID: 1, IsBot: true}, Text: "привет"}}, messenger)
	select {
	case got := <-texts:
		t.Fatalf("unexpected reply %q", got)
	case <-time.After(300 * time.Millisecond):
	}
}

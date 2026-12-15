package tg_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/testutil"
	"github.com/denis1011101/super_cm_bot/internal/tg"
	telegram "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

func TestPollTelegramUpdatesSubscribesToReactions(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	forms := make(chan *http.Request, 2)
	client := &http.Client{
		Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
			body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot"}}`
			if strings.HasSuffix(r.URL.Path, "/getUpdates") {
				if err := r.ParseMultipartForm(1 << 20); err != nil {
					return nil, err
				}
				forms <- r
				if r.Form.Get("offset") != "1" {
					<-r.Context().Done()
					return nil, r.Context().Err()
				}
				body = `{"ok":true,"result":[
					{"update_id":41,"message":{"message_id":5,"text":"hello"}},
					{"update_id":42,"my_chat_member":{"chat":{"id":-1},
						"old_chat_member":{"status":"left","user":{"id":123456}},
						"new_chat_member":{"status":"member","user":{"id":123456}}}},
					{"update_id":43,"message_reaction":{"chat":{"id":-1},"message_id":6}},
					{"update_id":44,"message_reaction_count":{"chat":{"id":-1},"message_id":6}}
				]}`
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		}),
	}

	updates := make(chan *models.Update, 4)
	options := append(tg.PollingOptions(), telegram.WithDefaultHandler(func(_ context.Context, _ *telegram.Bot, update *models.Update) {
		updates <- update
	}))
	bot := testutil.NewMockTelegramBot(t, client, options...)
	done := make(chan struct{})
	go func() {
		defer close(done)
		bot.Start(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	deadline := time.After(3 * time.Second)
	var batch []*models.Update
	for len(batch) < 4 {
		select {
		case update := <-updates:
			batch = append(batch, update)
		case <-deadline:
			t.Fatal("poller did not deliver all four updates")
		}
	}
	if batch[0].Message == nil || batch[1].MyChatMember == nil || batch[2].MessageReaction == nil || batch[3].MessageReactionCount == nil {
		t.Fatalf("unexpected decoded updates: %+v", batch)
	}
	request := <-forms
	var allowed []string
	if err := json.Unmarshal([]byte(request.Form.Get("allowed_updates")), &allowed); err != nil ||
		!slices.Equal(allowed, []string{"message", "my_chat_member", "message_reaction", "message_reaction_count"}) {
		t.Fatalf("allowed updates = %v, error = %v", allowed, err)
	}
	select {
	case request = <-forms:
		if got := request.Form.Get("offset"); got != "45" {
			t.Fatalf("next getUpdates offset = %q, want 45", got)
		}
	case <-deadline:
		t.Fatal("poller did not acknowledge the batch")
	}
}

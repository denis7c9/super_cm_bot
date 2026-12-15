package gemini

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/storage"
	"github.com/denis1011101/super_cm_bot/internal/testutil"
	"github.com/denis1011101/super_cm_bot/internal/tg"
	"github.com/go-telegram/bot/models"
)

func namedReaction(t *testing.T, updateID int, chatID int64, messageID int, old, new string) models.Update {
	t.Helper()
	var update models.Update
	err := json.Unmarshal(fmt.Appendf(nil, `{"update_id":%d,"message_reaction":{
		"chat":{"id":%d},"message_id":%d,"date":%d,"user":{"id":42,"first_name":"Маша"},
		"old_reaction":%s,"new_reaction":%s}}`, updateID, chatID, messageID, time.Now().Unix(), old, new), &update)
	if err != nil {
		t.Fatal(err)
	}
	return update
}

func TestTelegramReactionMemory(t *testing.T) {
	db := setupGeminiDB(t)
	const chatID = -987654321
	messenger := tg.NewMessenger(testutil.MockSendBot(t, true), db)
	messenger.SendMessage(chatID, "Реплика бота", 0)

	const fire = `[{"type":"emoji","emoji":"🔥"}]`
	const custom = `[{"type":"custom_emoji","custom_emoji_id":"123"}]`
	added := namedReaction(t, 100, chatID, 1, `[]`, fire)
	for _, update := range []models.Update{
		added,
		added,
		namedReaction(t, 101, chatID, 1, fire, custom),
		namedReaction(t, 102, chatID, 1, custom, `[]`),
		namedReaction(t, 103, chatID, 1, fire, fire),
		namedReaction(t, 104, chatID, 99, `[]`, fire),
		namedReaction(t, 105, chatID-1, 1, `[]`, fire),
	} {
		if err := RecordTelegramReaction(db, chatID, update); err != nil {
			t.Fatal(err)
		}
	}
	memory, err := storage.LoadGeminiMemoryContext(db, chatID, 20, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	want := "bot: Реплика бота\n" +
		"Маша: [Реакция на сообщение бота #1] добавил 🔥 «Реплика бота»\n" +
		"Маша: [Реакция на сообщение бота #1] добавил кастомный эмодзи 123 и убрал 🔥 «Реплика бота»\n" +
		"Маша: [Реакция на сообщение бота #1] убрал кастомный эмодзи 123 «Реплика бота»"
	if memory != want {
		t.Fatalf("reaction memory:\n%s\nwant:\n%s", memory, want)
	}
	if _, err := storage.ForgetGeminiUser(db, chatID, &models.User{ID: 42, FirstName: "Маша"}); err != nil {
		t.Fatal(err)
	}
	if memory, err = storage.LoadGeminiMemoryContext(db, chatID, 20, time.Now().Add(-time.Hour)); err != nil || memory != "bot: Реплика бота" {
		t.Fatalf("memory after deleting the actor's data = %q, error = %v", memory, err)
	}
}

func TestTelegramAnonymousReactionWithoutMessageText(t *testing.T) {
	db := setupGeminiDB(t)
	const chatID = -987654321
	messenger := tg.NewMessenger(testutil.MockSendBot(t, true), db)
	messenger.SendMessageWithoutMemory(chatID, "приватный ответ /myfacts", 0)

	var update models.Update
	if err := json.Unmarshal(fmt.Appendf(nil, `{"update_id":200,"message_reaction_count":{
		"chat":{"id":%d},"message_id":1,"date":%d,
		"reactions":[{"type":{"type":"emoji","emoji":"👍"},"total_count":3}]}}`, chatID, time.Now().Unix()), &update); err != nil {
		t.Fatal(err)
	}
	if err := RecordTelegramReaction(db, chatID, update); err != nil {
		t.Fatal(err)
	}
	want := "Telegram: [Анонимные реакции на сообщение бота #1] 👍 × 3"
	if memory, err := storage.LoadGeminiMemoryContext(db, chatID, 20, time.Now().Add(-time.Hour)); err != nil || memory != want {
		t.Fatalf("anonymous reaction memory = %q, want %q, error = %v", memory, want, err)
	}
}

func TestTelegramReactionToGeminiReplyInNextPrompt(t *testing.T) {
	db := setupGeminiDB(t)
	synctest.Test(t, func(t *testing.T) {
		const chatID = -987654321
		prompts := make(chan string, 2)
		client := &http.Client{Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
			var request Request
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				return nil, err
			}
			prompts <- request.Contents[0].Parts[0].Text
			body := `{"candidates":[{"content":{"parts":[{"text":"Ответ Gemini"}]}}]}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		agent := NewAgentWithConfig(Config{
			DB: db, Bot: testutil.MockSendBot(t, true), Client: client,
			APIKey: "test-key", APIBaseURL: "https://gemini.test", DisableSearch: true,
		})
		if !agent.TryRespondImmediate(geminiTestMessage(chatID)) {
			t.Fatal("first message was not processed")
		}
		if got := waitForGeminiReply(t, db, chatID); got != "Ответ Gemini" {
			t.Fatalf("first reply = %q", got)
		}
		<-prompts
		update := namedReaction(t, 201, chatID, 1, `[]`, `[{"type":"emoji","emoji":"🔥"}]`)
		if err := RecordTelegramReaction(db, chatID, update); err != nil {
			t.Fatal(err)
		}
		if !agent.TryRespondImmediate(geminiTestMessage(chatID)) {
			t.Fatal("next message was not processed")
		}
		select {
		case prompt := <-prompts:
			if !strings.Contains(prompt, "Маша: [Реакция на сообщение бота #1] добавил 🔥 «Ответ Gemini»") {
				t.Fatalf("reaction missing from the next prompt: %q", prompt)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("Gemini did not receive a second prompt")
		}
	})
}

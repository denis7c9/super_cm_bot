package gemini

import (
	"testing"
	"time"

	"github.com/go-telegram/bot/models"
)

func TestMaybeRunAutoCommand_OnlyRecordsGapWhenAccepted(t *testing.T) {
	now := time.Date(2026, time.December, 15, 12, 0, 0, 0, time.UTC)
	agent := NewAgentWithConfig(Config{
		Now: func() time.Time { return now },
	})
	agent.autoCmdRoll = func() bool { return true }

	msg := models.Message{Chat: models.Chat{ID: -100500}}
	accept := false
	var calls []string
	agent.SetAutoCommandHandler(func(_ models.Message, cmd string) bool {
		calls = append(calls, cmd)
		return accept
	})

	// Отклонённая планировщиком попытка не должна блокировать следующие на 2 часа.
	agent.maybeRunAutoCommand(msg, "/giga")
	now = now.Add(time.Minute)
	accept = true
	agent.maybeRunAutoCommand(msg, "/unh")

	// После успешного выполнения срабатывает пауза 2 часа.
	now = now.Add(time.Hour)
	agent.maybeRunAutoCommand(msg, "/giga")

	// Через 2 часа снова можно предлагать команду.
	now = now.Add(time.Hour)
	agent.maybeRunAutoCommand(msg, "/giga")

	want := []string{"/giga", "/unh", "/giga"}
	if len(calls) != len(want) {
		t.Fatalf("handler calls = %v, want %v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("handler call[%d] = %q, want %q", i, calls[i], want[i])
		}
	}
}

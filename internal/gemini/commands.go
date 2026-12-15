package gemini

import (
	rand "math/rand/v2"
	"time"

	"github.com/go-telegram/bot/models"
)

const (
	geminiAutoCmdMin = 10
	geminiAutoCmdMax = 20
	geminiAutoCmdGap = 2 * time.Hour
)

// AutoCommandHandler receives a command suggested by Gemini (e.g. "/giga" or "/unh")
// and returns true only when the command was actually accepted and executed.
type AutoCommandHandler func(models.Message, string) bool

func (a *Agent) SetAutoCommandHandler(handler AutoCommandHandler) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.autoCommand = handler
}

func defaultAutoCommandRoll() bool {
	denominator := geminiAutoCmdMin + rand.IntN(geminiAutoCmdMax-geminiAutoCmdMin+1) //nolint:gosec
	return rand.IntN(denominator) == 0                                               //nolint:gosec
}

func (a *Agent) maybeRunAutoCommand(source models.Message, cmd string) {
	if cmd == "" {
		return
	}

	a.mu.Lock()
	handler := a.autoCommand
	roll := a.autoCmdRoll
	lastRun := a.autoCommandLast[source.Chat.ID]
	now := a.now()
	if handler == nil || now.Sub(lastRun) < geminiAutoCmdGap {
		a.mu.Unlock()
		return
	}
	a.mu.Unlock()

	if roll != nil && !roll() {
		return
	}

	if !handler(source, cmd) {
		return
	}

	a.mu.Lock()
	a.autoCommandLast[source.Chat.ID] = a.now()
	a.mu.Unlock()
}

package game

import (
	"context"
	"log"
	"math/rand/v2"
	"time"

	"github.com/go-telegram/bot/models"
)

const (
	selectionMinInterval = 11 * time.Hour
	selectionJitter      = 2 * time.Hour
	selectionRetryDelay  = 30 * time.Minute
)

// SelectionScheduler coordinates automatic and manual selections for one chat.
// svc.mu protects the schedule together with the command execution.
type SelectionScheduler struct {
	svc     *Service
	chatID  int64
	next    *selectionCommand
	readyAt time.Time
	timerAt time.Time
	changed chan struct{}
}

// NewSelectionScheduler creates a scheduler bound to this game Service and chat.
func (s *Service) NewSelectionScheduler(chatID int64) *SelectionScheduler {
	scheduler := &SelectionScheduler{
		svc:     s,
		chatID:  chatID,
		next:    &gigaSelection,
		changed: make(chan struct{}, 1),
	}
	scheduler.plan(time.Now())
	return scheduler
}

func (s *SelectionScheduler) ChooseGiga(update models.Update) {
	s.svc.runManualSelection(&gigaSelection, update, s)
}

func (s *SelectionScheduler) ChooseUnhandsome(update models.Update) {
	s.svc.runManualSelection(&unhSelection, update, s)
}

// TryAutomatic takes an external suggestion (e.g. from Gemini) when its turn is ready.
// Returns true only when the selection actually completed.
func (s *SelectionScheduler) TryAutomatic(message models.Message, command string) bool {
	s.svc.mu.Lock()
	defer s.svc.mu.Unlock()

	if message.Chat.ID == 0 || message.Chat.ID != s.chatID || command != s.next.name || time.Now().Before(s.readyAt) {
		return false
	}
	completed := s.runAutomatic(&message)
	s.wake()
	return completed
}

// Run waits for the timer or for a manual or automatic selection to move it.
func (s *SelectionScheduler) Run(ctx context.Context) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		s.svc.mu.Lock()
		wait := time.Until(s.timerAt)
		s.svc.mu.Unlock()
		timer.Reset(wait)
		select {
		case <-ctx.Done():
			return
		case <-s.changed:
		case <-timer.C:
			s.runScheduled()
		}
	}
}

func (s *SelectionScheduler) runScheduled() {
	s.svc.mu.Lock()
	defer s.svc.mu.Unlock()

	if time.Now().Before(s.timerAt) {
		return
	}
	s.runAutomatic(&models.Message{Chat: models.Chat{ID: s.chatID}})
}

func (s *SelectionScheduler) runAutomatic(message *models.Message) bool {
	completed, retryAt := s.svc.runSelection(s.next, message, true)
	if completed {
		s.advance(time.Now())
		return true
	}
	if retryAt.IsZero() {
		retryAt = time.Now().Add(selectionRetryDelay)
	}
	s.readyAt = retryAt
	if s.timerAt.Before(retryAt) {
		s.timerAt = retryAt
	}
	log.Printf("Next scheduled %s attempt at %s (retry)", s.next.name, s.timerAt.Format(time.RFC3339))
	return false
}

func (s *SelectionScheduler) advance(at time.Time) {
	if s.next == &gigaSelection {
		s.next = &unhSelection
	} else {
		s.next = &gigaSelection
	}
	s.plan(at)
}

func (s *SelectionScheduler) plan(at time.Time) {
	s.readyAt = at.Add(selectionMinInterval)
	s.timerAt = s.readyAt.Add(rand.N(selectionJitter))
	log.Printf("Next scheduled %s attempt at %s", s.next.name, s.timerAt.Format(time.RFC3339))
}

func (s *SelectionScheduler) wake() {
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

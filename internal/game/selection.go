package game

import (
	"database/sql"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/config"
	"github.com/denis1011101/super_cm_bot/internal/storage"
	"github.com/denis1011101/super_cm_bot/internal/tg"
	"github.com/go-telegram/bot/models"
)

// Service coordinates all game commands (/pen, /giga, /unh, /top*) and owns
// the cooldown policy and mutex that serializes state-changing game operations.
type Service struct {
	db               *sql.DB
	messenger        *tg.Messenger
	cooldown         time.Duration
	onUserRegistered atomic.Pointer[func(chatID, userID int64)]
	mu               sync.Mutex
}

// SetOnUserRegistered attaches a non-blocking callback invoked after a new
// player is successfully registered in pens (from /pen, /giga, /unh, or a
// regular chat message). It may be invoked while s.mu is held, so it must
// never perform blocking I/O or call back into s.
func (s *Service) SetOnUserRegistered(fn func(chatID, userID int64)) {
	if fn == nil {
		s.onUserRegistered.Store(nil)
		return
	}
	s.onUserRegistered.Store(&fn)
}

// NewService creates a game Service. A non-positive cooldown falls back to the
// default production cooldown.
func NewService(db *sql.DB, messenger *tg.Messenger, cooldown time.Duration) *Service {
	if cooldown <= 0 {
		cooldown = (config.Config{}).SpinCooldown()
	}
	return &Service{
		db:        db,
		messenger: messenger,
		cooldown:  cooldown,
	}
}

type selectionCommand struct {
	name       string
	lastUpdate func(*sql.DB, int64) (time.Time, error)
	choose     func(*sql.DB, int64) (reply gameReply, completed bool)
}

func (s *Service) runManualSelection(c *selectionCommand, update models.Update, scheduler *SelectionScheduler) {
	s.mu.Lock()
	defer s.mu.Unlock()

	completed, _ := s.runSelection(c, update.Message, false)
	if completed && scheduler != nil && update.Message.Chat.ID == scheduler.chatID && c == scheduler.next {
		scheduler.advance(time.Now())
		scheduler.wake()
	}
}

// runSelection requires s.mu to be held.
func (s *Service) runSelection(c *selectionCommand, message *models.Message, automatic bool) (completed bool, retryAt time.Time) {
	update := models.Update{Message: message}
	if !automatic && !s.ensureSelectionCaller(update) {
		return false, time.Time{}
	}

	chatID := message.Chat.ID
	lastUpdate, err := c.lastUpdate(s.db, chatID)
	if err != nil {
		return false, time.Time{}
	}
	if s.checkIsSpinNotLegal(lastUpdate) {
		if automatic {
			return false, lastUpdate.Add(s.cooldown)
		}
		s.messenger.SendMessage(chatID, "Могу только по губам поводить. Приходи позже...", message.ID)
		return false, time.Time{}
	}

	if automatic && message.From != nil && !s.ensureSelectionCaller(update) {
		return false, time.Time{}
	}
	reply, completed := c.choose(s.db, chatID)
	if reply.text != "" && (completed || !automatic) {
		if reply.personal {
			s.messenger.SendMessageWithRedactedMemory(chatID, reply.text, reply.memoryText, message.ID)
		} else {
			s.messenger.SendMessage(chatID, reply.text, message.ID)
		}
	}
	return completed, time.Time{}
}

func (s *Service) ensureSelectionCaller(update models.Update) bool {
	userID := update.Message.From.ID
	exists, err := storage.UserExists(s.db, userID, update.Message.Chat.ID)
	if err != nil {
		log.Printf("Error checking if user exists: %v", err)
		return false
	}
	if !exists {
		log.Printf("User not found in database, registering: %v", userID)
		s.registerMember(update, true)
	}
	return true
}

func (s *Service) checkIsSpinNotLegal(lastUpdate time.Time) bool {
	if !lastUpdate.IsZero() {
		duration := time.Since(lastUpdate)
		if duration < s.cooldown {
			log.Printf("Spin is not legal: less than %s since last update", s.cooldown)
			return true
		}
	}
	log.Println("Spin is legal")
	return false
}

func (s *Service) registerMember(update models.Update, sendWelcomeMessage bool) {
	userID := update.Message.From.ID
	chatID := update.Message.Chat.ID
	userName := update.Message.From.Username

	if err := storage.RegisterUser(s.db, userID, chatID, userName); err != nil {
		log.Printf("Error registering user: %v", err)
		return
	}

	if sendWelcomeMessage {
		s.messenger.SendMessage(chatID, "Велком ту зе клаб, бади 😎🤝😎", update.Message.ID)
	}

	if cb := s.onUserRegistered.Load(); cb != nil && *cb != nil {
		(*cb)(chatID, userID)
	}

	fmt.Println("User registered in bot")
}

func isUserJoinEvent(update models.Update) bool {
	return update.Message.NewChatMembers != nil
}

func isUserLeaveEvent(update models.Update) bool {
	return update.Message.LeftChatMember != nil
}

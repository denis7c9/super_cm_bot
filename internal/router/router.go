package router

import (
	"context"
	"database/sql"
	"log"
	"math/rand"
	"regexp"
	"strings"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/game"
	"github.com/denis1011101/super_cm_bot/internal/gemini"
	"github.com/denis1011101/super_cm_bot/internal/reminder"
	"github.com/denis1011101/super_cm_bot/internal/storage"
	"github.com/denis1011101/super_cm_bot/internal/tg"
	telegram "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

// klewoRe матчит паттерн "@юзер клево/клёво" с необязательными знаками препинания в конце.
var klewoRe = regexp.MustCompile(`@\S+\s+кл[её]во[!?]?`)

// sosalRe матчит короткие утвердительные слова/фразы.
var sosalRe = regexp.MustCompile(`(?i)^(да|da|угу|ага|ну да|конечно|естественно|разумеется|точно|реально|всё так|все так|так|именно|верно|йеп|еп|ок|окей|yes|yep|yeah|yea|sure|ладно|допустим)\s*\?\s*$`)

type commandFunc func(models.Update)

// parseCommand parses a Telegram slash command and verifies that an explicit
// "@bot" target, if present, matches selfUsername (case-insensitively).
func parseCommand(text, selfUsername string) (cmd string, args []string, ok bool) {
	fields := strings.Fields(strings.TrimSpace(text))
	if len(fields) == 0 || !strings.HasPrefix(fields[0], "/") {
		return "", nil, false
	}

	name, target, hasTarget := strings.Cut(fields[0], "@")
	if hasTarget {
		if target == "" || selfUsername == "" || !strings.EqualFold(target, selfUsername) {
			return "", nil, false
		}
	}

	return strings.ToLower(name), fields[1:], true
}

// Router dispatches incoming Telegram updates to game commands, reminders, memory commands, and Gemini.
type Router struct {
	db               *sql.DB
	messenger        *tg.Messenger
	chatID           int64
	selfID           int64
	selfUsername     string
	game             *game.Service
	gemini           *gemini.Agent
	pendingReminders *reminder.PendingStore
	now              func() time.Time
	echoDelay        func() time.Duration
	commandHandler   map[string]commandFunc
}

// Config configures a Router instance.
type Config struct {
	DB               *sql.DB
	Messenger        *tg.Messenger
	ChatID           int64
	SelfID           int64
	SelfUsername     string
	Game             *game.Service
	Scheduler        *game.SelectionScheduler
	Gemini           *gemini.Agent
	PendingReminders *reminder.PendingStore
	Now              func() time.Time
	EchoDelay        func() time.Duration
}

func defaultEchoDelay() time.Duration {
	return time.Duration(2+rand.Intn(4)) * time.Second
}

func New(cfg Config) *Router {
	echoDelay := cfg.EchoDelay
	if echoDelay == nil {
		echoDelay = defaultEchoDelay
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	pendingReminders := cfg.PendingReminders
	if pendingReminders == nil {
		pendingReminders = reminder.NewPendingStore()
	}

	chooseGiga := cfg.Game.ChooseGiga
	chooseUnh := cfg.Game.ChooseUnhandsome
	if cfg.Scheduler != nil {
		chooseGiga = cfg.Scheduler.ChooseGiga
		chooseUnh = cfg.Scheduler.ChooseUnhandsome
	}

	r := &Router{
		db:               cfg.DB,
		messenger:        cfg.Messenger,
		chatID:           cfg.ChatID,
		selfID:           cfg.SelfID,
		selfUsername:     cfg.SelfUsername,
		game:             cfg.Game,
		gemini:           cfg.Gemini,
		pendingReminders: pendingReminders,
		now:              nowFn,
		echoDelay:        echoDelay,
	}

	r.commandHandler = map[string]commandFunc{
		"/pen":           cfg.Game.HandleSpin,
		"/giga":          chooseGiga,
		"/unhandsome":    chooseUnh,
		"/unh":           chooseUnh,
		"/toppens":       cfg.Game.TopLength,
		"/toplength":     cfg.Game.TopLength,
		"/toplen":        cfg.Game.TopLength,
		"/topgiga":       cfg.Game.TopGiga,
		"/topunhandsome": cfg.Game.TopUnhandsome,
		"/topunh":        cfg.Game.TopUnhandsome,
		"/memory":        func(u models.Update) { ShowMyGeminiFacts(u, r.messenger, r.db) },
		"/myfacts":       func(u models.Update) { ShowMyGeminiFacts(u, r.messenger, r.db) },
		"/forgetme":      func(u models.Update) { ForgetMyGeminiFacts(u, r.messenger, r.db) },
		"/reminders":     func(u models.Update) { ShowReminders(u, r.messenger, r.db) },
	}
	return r
}

// HandleUpdate processes a single Telegram update.
func (r *Router) HandleUpdate(_ context.Context, _ *telegram.Bot, event *models.Update) {
	if event.MessageReaction != nil || event.MessageReactionCount != nil {
		if err := gemini.RecordTelegramReaction(r.db, r.chatID, *event); err != nil {
			log.Printf("Record Telegram reaction: %v", err)
		}
		return
	}

	update := *event
	if update.MyChatMember != nil {
		HandleBotAddition(update, r.messenger)
		return
	}

	if update.Message == nil {
		return
	}

	chatID := update.Message.Chat.ID
	if chatID == r.chatID {
		r.handleGroupMessage(update)
	} else if update.Message.Chat.Type == models.ChatTypePrivate {
		HandlePrivateMessage(update, r.messenger)
	}
}

// isForeignBotCommand reports whether text is a slash command explicitly
// addressed to a different bot (e.g. "/start@other_bot").
func isForeignBotCommand(text, selfUsername string) bool {
	fields := strings.Fields(strings.TrimSpace(text))
	if len(fields) == 0 || !strings.HasPrefix(fields[0], "/") {
		return false
	}
	_, target, hasTarget := strings.Cut(fields[0], "@")
	if !hasTarget || target == "" {
		return false
	}
	return selfUsername == "" || !strings.EqualFold(target, selfUsername)
}

func (r *Router) handleGroupMessage(update models.Update) {
	if isForeignBotCommand(update.Message.Text, r.selfUsername) {
		return
	}

	chatID := update.Message.Chat.ID

	// Актуализируем список участников: по нему факты ИИ
	// связываются с людьми, даже если о них пишут в третьем лице.
	storage.RememberChatMember(r.db, chatID, update.Message.From)

	if cmd, args, ok := parseCommand(update.Message.Text, r.selfUsername); ok {
		if handler, exists := r.commandHandler[cmd]; exists && len(args) == 0 {
			gemini.RecordCommandMemory(r.db, chatID, update.Message.From, update.Message.Text)
			handler(update)
		} else if HandleDeleteReminder(update, r.messenger, r.db, r.selfUsername) {
			gemini.RecordCommandMemory(r.db, chatID, update.Message.From, update.Message.Text)
		} else {
			r.game.EnsureRegistered(update)
		}
	} else {
		r.game.EnsureRegistered(update)
	}

	// "сосал?" — реагируем на утвердительные ответы (1 из 5).
	if sosalRe.MatchString(strings.TrimSpace(update.Message.Text)) && rand.Intn(5) == 0 {
		delay := r.echoDelay()
		go func(chatID int64) {
			if delay > 0 {
				time.Sleep(delay)
			}
			r.messenger.SendMessage(chatID, "сосал?", 0)
		}(chatID)
	}

	// эхо: @юзер клево/клёво ? — повторить сообщение.
	if klewoRe.MatchString(strings.ToLower(update.Message.Text)) {
		delay := r.echoDelay()
		go func(chatID int64, text string) {
			if delay > 0 {
				time.Sleep(delay)
			}
			r.messenger.SendMessage(chatID, text, 0)
		}(chatID, update.Message.Text)
		return
	}

	// Если нас тегают или отвечают на наше сообщение -> прямой запрос.
	isMention := false
	if update.Message.Text != "" && r.selfUsername != "" {
		isMention = strings.Contains(strings.ToLower(update.Message.Text), "@"+strings.ToLower(r.selfUsername))
	}
	isReplyToBot := update.Message.ReplyToMessage != nil &&
		update.Message.ReplyToMessage.From != nil &&
		update.Message.ReplyToMessage.From.ID == r.selfID

	direct := isMention || isReplyToBot
	if r.gemini == nil {
		reminder.HandleDirectMessage(r.db, r.messenger, r.pendingReminders, *update.Message, r.selfUsername, direct, r.now())
		return
	}

	if direct {
		_ = r.gemini.TryRespondImmediate(*update.Message)
	} else {
		if reminder.HandleDirectMessage(r.db, r.messenger, r.pendingReminders, *update.Message, r.selfUsername, false, r.now()) {
			return
		}
		_ = r.gemini.TryRespond(update, r.chatID)
	}
}

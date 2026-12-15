package gemini

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	rand "math/rand/v2"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/agentbus"
	"github.com/denis1011101/super_cm_bot/internal/reminder"
	"github.com/denis1011101/super_cm_bot/internal/storage"
	"github.com/denis1011101/super_cm_bot/internal/tg"
	telegram "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

const (
	geminiMinCooldown  = 60 * time.Minute
	geminiMaxExtra     = 80 * time.Minute
	geminiMemoryWindow = storage.GeminiMemoryWindow
	geminiMemoryLimit  = 20
	geminiDelayMin     = 2 * time.Second
	geminiDelayRange   = 2 * time.Second
)

type Config struct {
	DB                 *sql.DB
	Bot                *telegram.Bot
	BotUsername        string
	Client             *http.Client
	Now                func() time.Time
	Search             SearchAdapter
	Model              string
	FallbackModels     []string
	SearchModel        string
	DisableSearch      bool
	APIKey             string
	APIKeys            []string // Ordered keys. A nonempty list takes precedence over APIKey.
	APIBaseURL         string
	MemoryWindow       time.Duration
	MemoryLimit        int
	AutoCommandHandler AutoCommandHandler
	ResponseDelay      func() time.Duration
	MaxAttempts        int
	RetryDelay         func(attempt int) time.Duration
}

type pendingResponse struct {
	message models.Message
}

type Agent struct {
	db             *sql.DB
	bot            *telegram.Bot
	botUsername    string
	client         *http.Client
	now            func() time.Time
	search         SearchAdapter
	model          string
	fallbackModels []string
	searchModel    string
	apiKeys        []string
	apiBaseURL     string
	memoryWindow   time.Duration
	memoryLimit    int
	autoCommand    AutoCommandHandler
	autoCmdRoll    func() bool
	responseDelay  func() time.Duration
	maxAttempts    int
	retryDelay     func(attempt int) time.Duration

	// busMu guards the status bus only. It is deliberately not mu: publishing
	// happens on the LLM path, which is sometimes reached while mu is held.
	busMu    sync.Mutex
	bus      *agentbus.Registry
	selfName string

	mu               sync.Mutex
	geminiLast       map[int64]time.Time
	autoCommandLast  map[int64]time.Time
	pendingResponses map[int64]*pendingResponse
}

func NewAgent(db *sql.DB, bot *telegram.Bot, botUsername string) *Agent {
	var fallbackModels []string
	if raw, ok := os.LookupEnv("GEMINI_FALLBACK_MODEL"); ok {
		fallbackModels = strings.Split(raw, ",")
	}
	searchModel, searchSet := os.LookupEnv("GEMINI_SEARCH_MODEL")
	disableSearch := searchSet && strings.TrimSpace(searchModel) == ""
	return NewAgentWithConfig(Config{
		DB:             db,
		Bot:            bot,
		BotUsername:    botUsername,
		Model:          os.Getenv("GEMINI_MODEL"),
		FallbackModels: fallbackModels,
		SearchModel:    searchModel,
		DisableSearch:  disableSearch,
		APIKey:         os.Getenv("GEMINI_API_KEY"),
		APIKeys:        strings.Split(os.Getenv("GEMINI_API_KEYS"), ","),
	})
}

func NewAgentWithConfig(cfg Config) *Agent {
	client := cfg.Client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	search := cfg.Search
	if search == nil {
		search = GoogleSearchAdapter{}
	}
	model := resolveGeminiModel(cfg.Model)
	searchModel := resolveGeminiSearchModel(cfg.SearchModel, cfg.DisableSearch)
	apiBaseURL := strings.TrimRight(cfg.APIBaseURL, "/")
	if apiBaseURL == "" {
		apiBaseURL = "https://generativelanguage.googleapis.com"
	}
	memoryWindow := cfg.MemoryWindow
	if memoryWindow <= 0 {
		memoryWindow = geminiMemoryWindow
	}
	memoryLimit := cfg.MemoryLimit
	if memoryLimit <= 0 {
		memoryLimit = geminiMemoryLimit
	}
	responseDelay := cfg.ResponseDelay
	if responseDelay == nil {
		responseDelay = randomResponseDelay
	}
	var fallbackModels []string
	if cfg.FallbackModels == nil {
		fallbackModels = defaultGeminiFallbacks(model)
	} else {
		fallbackModels = normalizeGeminiFallbackModels(model, cfg.FallbackModels)
	}
	maxAttempts := cfg.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = geminiMaxAttempts
	}
	retryDelay := cfg.RetryDelay
	if retryDelay == nil {
		retryDelay = defaultGeminiRetryDelay
	}

	return &Agent{
		db:               cfg.DB,
		bot:              cfg.Bot,
		botUsername:      cfg.BotUsername,
		client:           client,
		now:              nowFn,
		search:           search,
		model:            model,
		fallbackModels:   fallbackModels,
		searchModel:      searchModel,
		apiKeys:          normalizeGeminiAPIKeys(cfg.APIKeys, cfg.APIKey),
		apiBaseURL:       apiBaseURL,
		memoryWindow:     memoryWindow,
		memoryLimit:      memoryLimit,
		autoCommand:      cfg.AutoCommandHandler,
		autoCmdRoll:      defaultAutoCommandRoll,
		responseDelay:    responseDelay,
		maxAttempts:      maxAttempts,
		retryDelay:       retryDelay,
		geminiLast:       make(map[int64]time.Time),
		autoCommandLast:  make(map[int64]time.Time),
		pendingResponses: make(map[int64]*pendingResponse),
	}
}

func (a *Agent) TryRespond(update models.Update, targetChatID int64) bool {
	if update.Message == nil || update.Message.Chat.ID == 0 {
		return false
	}
	m := update.Message
	if m.Chat.ID != targetChatID {
		return false
	}
	if m.From != nil && m.From.IsBot {
		return false
	}

	text := strings.TrimSpace(m.Text)
	if text == "" || strings.HasPrefix(text, "/") {
		return false
	}

	fields := strings.Fields(text)
	if len(fields) > 0 && strings.HasPrefix(fields[0], "@") {
		mention := strings.TrimRight(fields[0], ".,:;!?")
		if a.botUsername == "" || !strings.EqualFold(mention, "@"+a.botUsername) {
			return false
		}
	}

	a.mu.Lock()
	if pending := a.pendingResponses[targetChatID]; pending != nil {
		if pending.message.ID == m.ID {
			a.mu.Unlock()
			return false
		}

		combined := *m
		if sameGeminiSender(pending.message.From, m.From) {
			combined.Text = strings.TrimSpace(pending.message.Text) + "\n" + text
		}
		next := &pendingResponse{message: combined}
		a.pendingResponses[targetChatID] = next
		delay := a.responseDelay()
		a.mu.Unlock()

		a.schedulePendingResponse(targetChatID, next, delay)
		return true
	}

	nextAvail := a.geminiLast[targetChatID]
	if a.now().Before(nextAvail) {
		a.mu.Unlock()
		return false
	}
	extraMinutes := rand.IntN(int(geminiMaxExtra/time.Minute) + 1) //nolint:gosec
	cooldown := geminiMinCooldown + time.Duration(extraMinutes)*time.Minute
	a.geminiLast[targetChatID] = a.now().Add(cooldown)

	pending := &pendingResponse{message: *m}
	a.pendingResponses[targetChatID] = pending
	delay := a.responseDelay()
	a.mu.Unlock()

	a.schedulePendingResponse(targetChatID, pending, delay)
	return true
}

func randomResponseDelay() time.Duration {
	milliseconds := rand.IntN(int(geminiDelayRange/time.Millisecond) + 1) //nolint:gosec
	return geminiDelayMin + time.Duration(milliseconds)*time.Millisecond
}

func sameGeminiSender(first, second *models.User) bool {
	if first == nil || second == nil {
		return false
	}
	if first.ID != 0 || second.ID != 0 {
		return first.ID == second.ID
	}
	return first.Username != "" && strings.EqualFold(first.Username, second.Username)
}

func (a *Agent) schedulePendingResponse(chatID int64, pending *pendingResponse, delay time.Duration) {
	if delay < 0 {
		delay = 0
	}

	go func() {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		<-timer.C

		a.mu.Lock()
		if a.pendingResponses[chatID] != pending {
			a.mu.Unlock()
			return
		}
		delete(a.pendingResponses, chatID)
		a.mu.Unlock()

		if err := a.respond(pending.message, false); err != nil {
			a.mu.Lock()
			delete(a.geminiLast, chatID)
			a.mu.Unlock()
			log.Printf("Agent.TryRespond: llm/send error: %v", err)
		}
	}()
}

func (a *Agent) TryRespondImmediate(m models.Message) bool {
	if m.From != nil && m.From.IsBot {
		return false
	}
	text := strings.TrimSpace(m.Text)
	if text == "" || strings.HasPrefix(text, "/") {
		return false
	}

	msgTime := time.Unix(int64(m.Date), 0)
	if a.now().Sub(msgTime) > 5*time.Minute {
		return false
	}

	// отменяем отложенный ответ, но сохраняем кулдаун:
	// иначе следующее обычное сообщение сразу запланирует ещё один ответ
	if m.Chat.ID != 0 {
		a.mu.Lock()
		delete(a.pendingResponses, m.Chat.ID)
		a.mu.Unlock()
	}

	go func(msg models.Message) {
		if err := a.respond(msg, true); err != nil {
			log.Printf("Agent.TryRespondImmediate: llm/send error: %v", err)
		}
	}(m)

	return true
}

func (a *Agent) respond(m models.Message, direct bool) error {
	if m.Chat.ID == 0 {
		return fmt.Errorf("message.Chat is nil")
	}

	userText := strings.TrimSpace(m.Text)
	if userText == "" {
		return nil
	}

	now := a.now()
	msgTime := time.Unix(int64(m.Date), 0)
	if now.Sub(msgTime) > 5*time.Minute {
		return nil
	}

	userRole := memorySpeakerName(m.From)
	systemPrompt, _ := getPersonas(userText, now)
	if direct {
		systemPrompt += reminder.SystemPrompt(now)
	}

	memoryContext, err := storage.LoadGeminiMemoryContext(a.db, m.Chat.ID, a.memoryLimit, now.Add(-a.memoryWindow))
	if err != nil {
		return fmt.Errorf("load memory context: %w", err)
	}

	factsContext, err := maybeLoadGeminiFactsContext(a.db, m.Chat.ID)
	if err != nil {
		log.Printf("Agent.respond: load facts context error: %v", err)
	}
	botID := int64(0)
	if a.bot != nil {
		botID = a.bot.ID()
	}
	replyContext := buildGeminiReplyContext(m.ReplyToMessage, botID)
	finalUserText := buildGeminiUserPrompt(userRole, userText, memoryContext, factsContext, replyContext)

	useSearch := a.search != nil && a.search.ShouldSearch(userText)
	reply, err := a.callLLM(context.Background(), systemPrompt, finalUserText, userText, useSearch)
	if err != nil {
		return err
	}
	reply = cleanLLMReply(reply)
	reply, factsToSave := extractGeminiSaveFacts(reply)
	reply, autoCommand := extractGeminiAutoCommand(reply)
	var savedReminderID int64
	if direct {
		var parsedReminder *reminder.ParsedReminder
		reply, parsedReminder = reminder.ExtractFromGemini(reply, now)
		if parsedReminder != nil {
			switch {
			case parsedReminder.NeedsTime:
				reply = reminder.AskTimeText
			case parsedReminder.InPast:
				if reply == "" {
					reply = "⏰ Это время уже прошло."
				} else {
					reply += "\n⏰ Это время уже прошло."
				}
			default:
				rem := reminder.Reminder{
					ChatID:      m.Chat.ID,
					UserID:      tgUserID(m.From),
					UserMention: reminder.UserMention(m.From),
					Text:        parsedReminder.Text,
					EventAt:     parsedReminder.EventAt,
					RemindAt:    parsedReminder.RemindAt,
					CreatedAt:   now,
				}
				if a.db != nil {
					id, saveErr := reminder.Save(a.db, rem)
					if saveErr != nil {
						log.Printf("Agent.respond: save reminder error: %v", saveErr)
					} else {
						savedReminderID = id
						confirm := reminder.FormatConfirmation(rem, now)
						if reply == "" {
							reply = confirm
						} else {
							reply += "\n" + confirm
						}
					}
				} else {
					confirm := reminder.FormatConfirmation(rem, now)
					if reply == "" {
						reply = confirm
					} else {
						reply += "\n" + confirm
					}
				}
			}
		}
	}
	if reply == "" {
		return errors.New("empty llm reply")
	}

	if a.bot == nil {
		saveGeminiArtifacts(a.db, m.Chat.ID, m.From, userRole, userText, reply, 0, factsToSave, a.now())
		return nil
	}

	sentID, sendErr := tg.SendRaw(m.Chat.ID, reply, a.bot, m.ID)
	if sendErr != nil {
		if savedReminderID > 0 && a.db != nil {
			if _, delErr := reminder.Delete(a.db, m.Chat.ID, savedReminderID); delErr != nil {
				log.Printf("Agent.respond: rollback reminder %d error: %v", savedReminderID, delErr)
			}
		}
		return sendErr
	}
	saveGeminiArtifacts(a.db, m.Chat.ID, m.From, userRole, userText, reply, sentID, factsToSave, a.now())
	a.maybeRunAutoCommand(m, autoCommand)
	return nil
}

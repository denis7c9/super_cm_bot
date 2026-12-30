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

	"github.com/denis7c9/super_cm_bot/internal/agentbus"
	"github.com/denis7c9/super_cm_bot/internal/reminder"
	"github.com/denis7c9/super_cm_bot/internal/storage"
	"github.com/denis7c9/super_cm_bot/internal/tg"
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
	SelfID             int64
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
	PendingReminders   *reminder.PendingStore
	ResponseDelay      func() time.Duration
	AttemptTimeout     time.Duration
	MaxAttempts        int
	RetryDelay         func(attempt int) time.Duration
}

type pendingResponse struct {
	message models.Message
}

type Agent struct {
	db               *sql.DB
	bot              *telegram.Bot
	selfID           int64
	botUsername      string
	client           *http.Client
	now              func() time.Time
	search           SearchAdapter
	model            string
	fallbackModels   []string
	searchModel      string
	apiKeys          []string
	apiBaseURL       string
	memoryWindow     time.Duration
	memoryLimit      int
	autoCommand      AutoCommandHandler
	autoCmdRoll      func() bool
	pendingReminders *reminder.PendingStore
	responseDelay    func() time.Duration
	attemptTimeout   time.Duration
	maxAttempts      int
	retryDelay       func(attempt int) time.Duration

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
	attemptTimeout := cfg.AttemptTimeout
	if attemptTimeout <= 0 {
		attemptTimeout = geminiAttemptTimeout
	}
	client := cfg.Client
	if client == nil {
		client = &http.Client{Timeout: attemptTimeout}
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
	pendingReminders := cfg.PendingReminders
	if pendingReminders == nil {
		pendingReminders = reminder.NewPendingStore()
	}

	return &Agent{
		db:               cfg.DB,
		bot:              cfg.Bot,
		selfID:           cfg.SelfID,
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
		pendingReminders: pendingReminders,
		responseDelay:    responseDelay,
		attemptTimeout:   attemptTimeout,
		maxAttempts:      maxAttempts,
		retryDelay:       retryDelay,
		geminiLast:       make(map[int64]time.Time),
		autoCommandLast:  make(map[int64]time.Time),
		pendingResponses: make(map[int64]*pendingResponse),
	}
}

// SetPendingReminders attaches a shared PendingStore so multi-turn reminder
// clarifications work consistently across direct mentions and follow-up replies.
func (a *Agent) SetPendingReminders(store *reminder.PendingStore) {
	if a == nil || store == nil {
		return
	}
	a.mu.Lock()
	a.pendingReminders = store
	a.mu.Unlock()
}

func (a *Agent) botID() int64 {
	if a == nil {
		return 0
	}
	if a.selfID != 0 {
		return a.selfID
	}
	if a.bot != nil {
		return a.bot.ID()
	}
	return 0
}

func (a *Agent) getPendingReminders() *reminder.PendingStore {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.pendingReminders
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
		if shouldCombinePendingMessages(pending.message, *m) {
			combined.Text = strings.TrimSpace(pending.message.Text) + "\n" + text
			if combined.ReplyToMessage == nil && pending.message.ReplyToMessage != nil {
				combined.ReplyToMessage = pending.message.ReplyToMessage
			}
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

func shouldCombinePendingMessages(prev, curr models.Message) bool {
	if !sameGeminiSender(prev.From, curr.From) {
		return false
	}
	if curr.ReplyToMessage == nil {
		// Keep combining plain follow-ups with either another plain message or
		// the previous quoted reply so the original addressee is preserved.
		return true
	}
	if prev.ReplyToMessage == nil {
		// Never attribute an earlier independent message to a new explicit reply.
		return false
	}
	return sameGeminiReplyTarget(prev.ReplyToMessage, curr.ReplyToMessage)
}

func sameGeminiReplyTarget(first, second *models.Message) bool {
	if first == nil || second == nil {
		return false
	}
	if first.ID == 0 || second.ID == 0 || first.ID != second.ID {
		return false
	}
	if first.Chat.ID != 0 && second.Chat.ID != 0 && first.Chat.ID != second.Chat.ID {
		return false
	}
	return sameGeminiSender(first.From, second.From)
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
	pending := a.getPendingReminders()
	userID := tgUserID(m.From)
	if direct {
		if match, ok := pending.ResolveFollowUp(m, a.botUsername, true, now); ok {
			if match.Suppressed {
				return nil
			}
			return a.respondLocalReminder(m, userRole, userText, match.Parsed, &match, now)
		}
		if localParsed, ok := reminder.ParseDirectRequest(userText, a.botUsername, now); ok {
			return a.respondLocalReminder(m, userRole, userText, localParsed, nil, now)
		}
	}

	botID := a.botID()
	indirectReply := !direct && m.ReplyToMessage != nil && !isGeminiSelfMessage(m.ReplyToMessage.From, botID)

	systemPrompt, _ := getPersonas(userText, now)
	if direct {
		systemPrompt += reminder.SystemPrompt(now)
	} else if indirectReply {
		systemPrompt += indirectReplySystemRule()
	}

	memoryContext, err := storage.LoadGeminiMemoryContext(a.db, m.Chat.ID, a.memoryLimit, now.Add(-a.memoryWindow))
	if err != nil {
		return fmt.Errorf("load memory context: %w", err)
	}

	factsContext, err := maybeLoadGeminiFactsContext(a.db, m.Chat.ID)
	if err != nil {
		log.Printf("Agent.respond: load facts context error: %v", err)
	}
	replyContext := buildGeminiReplyContext(m.ReplyToMessage, botID)
	addressingContext := buildGeminiAddressingContext(userRole, m.ReplyToMessage, botID, direct)
	finalUserText := buildGeminiUserPromptWithAddressing(userRole, userText, memoryContext, factsContext, replyContext, addressingContext)

	useSearch := a.search != nil && a.search.ShouldSearch(userText)
	reply, err := a.callLLM(context.Background(), systemPrompt, finalUserText, userText, useSearch)
	if err != nil {
		if direct && reminder.IsReminderRequest(userText, a.botUsername) {
			_, sendErr := a.sendReminderReply(m, userRole, userText, reminder.UnclearReminderText, 0, nil)
			return sendErr
		}
		return err
	}
	reply = cleanLLMReply(reply)
	hasNoReplyToken := geminiNoReplyTagRe.MatchString(reply)
	reply = stripGeminiNoReplyTag(reply)
	reply, factsToSave := extractGeminiSaveFacts(reply)
	reply, autoCommand := extractGeminiAutoCommand(reply)
	if indirectReply && hasNoReplyToken {
		// Suppress any hallucinated reminder tags as well so intentional silence
		// never leaks text or triggers side effects.
		cleanedWithoutReminder, _ := reminder.ExtractFromGemini(reply, now)
		if strings.TrimSpace(cleanedWithoutReminder) == "" {
			log.Printf("Agent.respond: intentional no-reply for indirect reply in chat=%d", m.Chat.ID)
			return nil
		}
		reply = strings.TrimSpace(cleanedWithoutReminder)
	}
	var (
		savedReminderID int64
		draftSeq        uint64
	)
	if direct {
		var parsedReminder *reminder.ParsedReminder
		reply, parsedReminder = reminder.ExtractFromGemini(reply, now)
		if parsedReminder != nil {
			if clarification, needClarify := reminder.ClarificationFor(parsedReminder); needClarify {
				if parsedReminder.NeedsTime || parsedReminder.NeedsText {
					draftSeq = pending.SaveDraft(m.Chat.ID, userID, parsedReminder, now)
				}
				reply = clarification
			} else {
				rem := reminder.Reminder{
					ChatID:      m.Chat.ID,
					UserID:      userID,
					UserMention: reminder.UserMention(m.From),
					Text:        parsedReminder.Text,
					EventAt:     parsedReminder.EventAt,
					RemindAt:    parsedReminder.RemindAt,
					CreatedAt:   now,
				}
				id, saveErr := reminder.Save(a.db, rem)
				if saveErr != nil {
					log.Printf("Agent.respond: save reminder error: %v", saveErr)
					reply = "Не получилось сохранить напоминание. Попробуй позже."
				} else {
					savedReminderID = id
					confirm := reminder.FormatConfirmation(rem, now)
					if reply == "" {
						reply = confirm
					} else {
						reply += "\n" + confirm
					}
				}
			}
		} else if reminder.IsReminderRequest(userText, a.botUsername) && strings.TrimSpace(reply) != reminder.AskTimeText {
			// Gemini ответил без валидного тега (например, "У" или ложное обещание):
			// не обещаем напомнить без записи в БД — просим уточнить.
			reply = reminder.UnclearReminderText
		}
	}
	if reply == "" {
		if draftSeq != 0 {
			pending.ClearDraft(m.Chat.ID, userID, draftSeq)
		}
		return errors.New("empty llm reply")
	}

	sentID, err := a.sendReminderReply(m, userRole, userText, reply, savedReminderID, factsToSave)
	if err != nil {
		if draftSeq != 0 {
			pending.ClearDraft(m.Chat.ID, userID, draftSeq)
		}
		return err
	}
	if draftSeq != 0 && sentID != 0 {
		pending.SetPromptMessageID(m.Chat.ID, userID, draftSeq, sentID)
	}
	if savedReminderID > 0 {
		pending.Clear(m.Chat.ID, userID)
	}
	a.maybeRunAutoCommand(m, autoCommand)
	return nil
}

func (a *Agent) respondLocalReminder(m models.Message, userRole, userText string, parsed *reminder.ParsedReminder, match *reminder.FollowUpMatch, now time.Time) error {
	pending := a.getPendingReminders()
	userID := tgUserID(m.From)
	fromFollow := match != nil
	if clarification, needClarify := reminder.ClarificationFor(parsed); needClarify {
		var draftSeq uint64
		if parsed.NeedsTime || parsed.NeedsText {
			draftSeq = pending.SaveDraft(m.Chat.ID, userID, parsed, now)
		} else if !fromFollow && parsed.InPast {
			pending.Clear(m.Chat.ID, userID)
		}
		sentID, err := a.sendReminderReply(m, userRole, userText, clarification, 0, nil)
		if err != nil {
			if draftSeq != 0 {
				pending.ClearDraft(m.Chat.ID, userID, draftSeq)
			}
			return err
		}
		if draftSeq != 0 && sentID != 0 {
			pending.SetPromptMessageID(m.Chat.ID, userID, draftSeq, sentID)
		}
		return nil
	}

	rem := reminder.Reminder{
		ChatID:      m.Chat.ID,
		UserID:      userID,
		UserMention: reminder.UserMention(m.From),
		Text:        parsed.Text,
		EventAt:     parsed.EventAt,
		RemindAt:    parsed.RemindAt,
		CreatedAt:   now,
	}
	id, err := reminder.Save(a.db, rem)
	if err != nil {
		if match != nil {
			match.Restore()
		}
		log.Printf("Agent.respondLocalReminder: save reminder error: %v", err)
		_, sendErr := a.sendReminderReply(m, userRole, userText, "Не получилось сохранить напоминание. Попробуй позже.", 0, nil)
		return sendErr
	}

	confirm := reminder.FormatConfirmation(rem, now)
	if _, err := a.sendReminderReply(m, userRole, userText, confirm, id, nil); err != nil {
		if match != nil {
			match.Restore()
		}
		return err
	}
	if match != nil {
		match.Commit()
	} else {
		pending.Clear(m.Chat.ID, userID)
	}
	return nil
}

func (a *Agent) sendReminderReply(m models.Message, userRole, userText, reply string, savedReminderID int64, factsToSave []storage.GeminiUserFact) (int, error) {
	if a.bot == nil {
		saveGeminiArtifacts(a.db, m.Chat.ID, m.From, userRole, userText, reply, 0, factsToSave, a.now())
		return 0, nil
	}

	sentID, sendErr := tg.SendRaw(m.Chat.ID, reply, a.bot, m.ID)
	if sendErr != nil {
		if savedReminderID > 0 && a.db != nil {
			if _, delErr := reminder.Delete(a.db, m.Chat.ID, savedReminderID); delErr != nil {
				log.Printf("Agent.respond: rollback reminder %d error: %v", savedReminderID, delErr)
			}
		}
		return 0, sendErr
	}
	saveGeminiArtifacts(a.db, m.Chat.ID, m.From, userRole, userText, reply, sentID, factsToSave, a.now())
	return sentID, nil
}

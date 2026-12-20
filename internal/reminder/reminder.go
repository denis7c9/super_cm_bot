package reminder

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"
	"unicode"

	"github.com/denis1011101/super_cm_bot/internal/storage"
	"github.com/denis1011101/super_cm_bot/internal/tg"
	telegram "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

const (
	// TimezoneName — часовой пояс всех пользовательских напоминаний (Екатеринбург, UTC+5).
	TimezoneName = "Asia/Yekaterinburg"
	// LeadTime — за сколько до события бот напоминает по умолчанию.
	LeadTime = 6 * time.Hour
	// AskTimeText — ответ, когда пользователь указал только дату без времени.
	AskTimeText = "Эй, во сколько напомнить?"

	reminderPollInterval    = 30 * time.Second
	reminderSendTimeout     = 10 * time.Second
	reminderDecorateTimeout = 4 * time.Second
	maxConcurrentDeliveries = 4
	minLivePhraseRunes      = 3
	maxLivePhraseRunes      = 120
	markSentMaxAttempts     = 3
	markSentRetryDelay      = 25 * time.Millisecond
)

type deliveredKey struct {
	db *sql.DB
	id int64
}

type deliveredPendingMark struct {
	sentAt time.Time
	msgID  int
	text   string
}

var (
	reminderLocationOnce sync.Once
	reminderLocation     *time.Location
	reminderProcessMu    sync.Mutex

	deliveredMu       sync.Mutex
	deliveredUnmarked = make(map[deliveredKey]deliveredPendingMark)

	geminiReminderTagRe = regexp.MustCompile(`(?is)\[(REMIND_AT|REMIND):\s*(.*?)\]`)
	reminderDateOnlyRe  = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	anyBotTagRe         = regexp.MustCompile(`(?is)\[(?:SAVE|CMD|REMIND_AT|REMIND):[^\]]*\]`)
)

// PhraseGenerator generates an optional short live phrase in the bot's voice
// for a due reminder. Implementations must respect ctx cancellation/timeout.
type PhraseGenerator func(ctx context.Context, r Reminder, now time.Time) (string, error)

// Location возвращает часовой пояс Екатеринбурга (UTC+5).
func Location() *time.Location {
	reminderLocationOnce.Do(func() {
		loc, err := time.LoadLocation(TimezoneName)
		if err != nil {
			loc = time.FixedZone(TimezoneName, 5*3600)
		}
		reminderLocation = loc
	})
	return reminderLocation
}

// Reminder описывает пользовательское напоминание, хранящееся в SQLite.
type Reminder struct {
	ID          int64
	ChatID      int64
	UserID      int64
	UserMention string
	Text        string
	EventAt     time.Time
	RemindAt    time.Time
	SentAt      *time.Time
	CreatedAt   time.Time
}

// ParsedReminder — результат разбора просьбы о напоминании (локального или из тега Gemini).
type ParsedReminder struct {
	Text        string
	EventAt     time.Time
	RemindAt    time.Time
	NeedsTime   bool
	NeedsText   bool
	InPast      bool
	Cancelled   bool
	ExactTime   bool
	HasDate     bool
	Date        time.Time
	HasTime     bool
	Hour        int
	Minute      int
	RelDuration time.Duration
	HasLead     bool
	Lead        time.Duration
}

// SystemPrompt returns the reminder instructions appended to Gemini's system prompt.
func SystemPrompt(now time.Time) string {
	yekat := now.In(Location())
	var b strings.Builder
	b.WriteString(" CURRENT TIME (Asia/Yekaterinburg, UTC+5): ")
	b.WriteString(yekat.Format("2006-01-02 15:04 (Monday)"))
	b.WriteString(". REMINDER RULE: If the user asks to remind about something (or replies with a time to your previous question about reminder time):")
	b.WriteString(" 1) If only a date is given WITHOUT any clock time (e.g. 'напомни калик 20 декабря'), DO NOT output any [REMIND] tag; reply ONLY with: ")
	b.WriteString(AskTimeText)
	b.WriteString(" 2) If an event date AND clock time are known (either from this message or combining with previous chat memory/reply), write a short confirmation in your style (do NOT calculate or state the remind time yourself) and append one tag after the visible reply: [REMIND: YYYY-MM-DD HH:MM | short event text] where YYYY-MM-DD HH:MM is the event time in Asia/Yekaterinburg (the bot automatically reminds 6 hours before the event).")
	b.WriteString(" 3) Only if the user explicitly states the exact moment to send the reminder itself (e.g. 'напомни через 2 часа', 'напомни ровно в 14:00', or answers 'в 14:00' directly to 'во сколько напомнить?'), append [REMIND_AT: YYYY-MM-DD HH:MM | short event text] instead.")
	b.WriteString(" Tags do not count toward the 50-character length limit.")
	return b.String()
}

// ExtractFromGemini извлекает и удаляет теги [REMIND: ...] / [REMIND_AT: ...] из ответа модели.
func ExtractFromGemini(raw string, now time.Time) (string, *ParsedReminder) {
	matches := geminiReminderTagRe.FindAllStringSubmatch(raw, -1)
	if len(matches) == 0 {
		return strings.TrimSpace(raw), nil
	}

	cleaned := geminiReminderTagRe.ReplaceAllString(raw, "")
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	cleaned = strings.TrimSpace(cleaned)

	for _, match := range matches {
		if len(match) < 3 {
			continue
		}
		tagType := strings.ToUpper(strings.TrimSpace(match[1]))
		parsed, ok := parseReminderTagPayload(tagType == "REMIND_AT", match[2], now)
		if ok {
			return cleaned, parsed
		}
	}
	return cleaned, nil
}

func parseReminderTagPayload(exactTime bool, payload string, now time.Time) (*ParsedReminder, bool) {
	payload = strings.TrimSpace(payload)
	if payload == "" {
		return nil, false
	}

	var rawTime, text string
	for _, sep := range []string{"|", "—", "–"} {
		parts := strings.SplitN(payload, sep, 2)
		if len(parts) == 2 {
			rawTime = strings.TrimSpace(parts[0])
			text = normalizeReminderText(parts[1])
			break
		}
	}
	if rawTime == "" || text == "" {
		return nil, false
	}

	if reminderDateOnlyRe.MatchString(rawTime) {
		parsed := &ParsedReminder{Text: text, NeedsTime: true}
		if d, err := time.ParseInLocation("2006-01-02", rawTime, Location()); err == nil {
			parsed.HasDate = true
			parsed.Date = d
		}
		return parsed, true
	}

	loc := Location()
	eventAt, ok := parseReminderDateTime(rawTime, loc)
	if !ok {
		return nil, false
	}

	nowLoc := now.In(loc)
	if !eventAt.After(nowLoc) {
		return &ParsedReminder{
			Text:      text,
			EventAt:   eventAt,
			RemindAt:  eventAt,
			InPast:    true,
			ExactTime: exactTime,
		}, true
	}

	return &ParsedReminder{
		Text:      text,
		EventAt:   eventAt,
		RemindAt:  computeRemindAt(eventAt, nowLoc, exactTime),
		ExactTime: exactTime,
	}, true
}

func parseReminderDateTime(raw string, loc *time.Location) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	layouts := []string{
		"2006-01-02 15:04",
		"2006-01-02T15:04",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
		time.RFC3339,
	}
	for _, layout := range layouts {
		if layout == time.RFC3339 {
			if t, err := time.Parse(layout, raw); err == nil {
				return t.In(loc), true
			}
			continue
		}
		if t, err := time.ParseInLocation(layout, raw, loc); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func normalizeReminderText(raw string) string {
	cleaned := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
	if runes := []rune(cleaned); len(runes) > 200 {
		cleaned = string(runes[:199]) + "…"
	}
	return cleaned
}

// UserMention formats a Telegram user mention for reminder notifications.
func UserMention(user *models.User) string {
	if user == nil {
		return ""
	}
	if username := strings.TrimPrefix(strings.TrimSpace(user.Username), "@"); username != "" {
		return "@" + username
	}
	if first := strings.TrimSpace(user.FirstName); first != "" {
		return first
	}
	return ""
}

// FormatConfirmation форматирует строку подтверждения с точным временем напоминания по Екатеринбургу.
func FormatConfirmation(r Reminder, now time.Time) string {
	loc := Location()
	nowLoc := now.In(loc)
	remLoc := r.RemindAt.In(loc)
	evLoc := r.EventAt.In(loc)

	remStr := formatReminderDateTime(remLoc, nowLoc)
	if !evLoc.After(remLoc) {
		return fmt.Sprintf("⏰ Напомню %s (Екб)", remStr)
	}
	if sameYekatDay(remLoc, evLoc) {
		return fmt.Sprintf("⏰ Напомню %s Екб (событие в %s)", remStr, evLoc.Format("15:04"))
	}
	return fmt.Sprintf("⏰ Напомню %s Екб (событие %s)", remStr, formatReminderDateTime(evLoc, nowLoc))
}

// FormatNotification форматирует базовое сообщение напоминания с адресатом, сутью и временем события.
func FormatNotification(r Reminder, now time.Time) string {
	loc := Location()
	nowLoc := now.In(loc)
	remLoc := r.RemindAt.In(loc)
	evLoc := r.EventAt.In(loc)

	prefix := "⏰ Напоминаю: "
	if mention := strings.TrimSpace(r.UserMention); mention != "" {
		prefix = fmt.Sprintf("⏰ %s, напоминаю: ", mention)
	}
	if !evLoc.After(remLoc) {
		return prefix + r.Text
	}
	return fmt.Sprintf("%s%s (%s Екб)", prefix, r.Text, formatRelativeEventTime(evLoc, nowLoc))
}

// BuildNotification собирает текст доставки: базовое FormatNotification под контролем кода
// плюс опциональная короткая живая фраза от decorate. При ошибке, таймауте или непригодном
// ответе возвращает обычный FormatNotification.
func BuildNotification(ctx context.Context, r Reminder, now time.Time, decorate PhraseGenerator) string {
	base := FormatNotification(r, now)
	if decorate == nil {
		return base
	}

	raw, err := decorate(ctx, r, now)
	if err != nil {
		log.Printf("BuildNotification: phrase generation failed for reminder #%d: %v", r.ID, err)
		return base
	}

	phrase, ok := sanitizeLivePhrase(raw)
	if !ok {
		return base
	}
	return base + "\n" + phrase
}

// sanitizeLivePhrase очищает фразу от служебных тегов и проверяет, что она пригодна
// как короткая живая реплика (без команд, промпт-утечек и однобуквенного мусора).
func sanitizeLivePhrase(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	// Убираем блоки кода, если модель сгаллюцинировала.
	for {
		start := strings.Index(s, "```")
		if start == -1 {
			break
		}
		end := strings.Index(s[start+3:], "```")
		if end == -1 {
			s = strings.TrimSpace(s[:start])
			break
		}
		s = strings.TrimSpace(s[:start] + " " + s[start+3+end+3:])
	}
	s = strings.ReplaceAll(s, "tool_code", "")
	s = anyBotTagRe.ReplaceAllString(s, "")
	s = strings.Join(strings.Fields(s), " ")
	s = strings.TrimSpace(s)

	if s == "" || strings.HasPrefix(s, "/") {
		return "", false
	}
	if strings.ContainsAny(s, "[]") {
		return "", false
	}
	upper := strings.ToUpper(s)
	if strings.Contains(upper, "REMINDER RULE") || strings.Contains(upper, "CURRENT TIME") {
		return "", false
	}

	runes := []rune(s)
	if len(runes) < minLivePhraseRunes || len(runes) > maxLivePhraseRunes {
		return "", false
	}
	hasLetter := false
	for _, r := range runes {
		if unicode.IsLetter(r) {
			hasLetter = true
			break
		}
	}
	if !hasLetter {
		return "", false
	}
	return s, true
}

func formatReminderDateTime(t, now time.Time) string {
	if t.Year() != now.Year() {
		return t.Format("02.01.2006 в 15:04")
	}
	return t.Format("02.01 в 15:04")
}

func formatRelativeEventTime(eventAt, now time.Time) string {
	if sameYekatDay(eventAt, now) {
		return "сегодня в " + eventAt.Format("15:04")
	}
	if sameYekatDay(eventAt, now.AddDate(0, 0, 1)) {
		return "завтра в " + eventAt.Format("15:04")
	}
	return formatReminderDateTime(eventAt, now)
}

func sameYekatDay(a, b time.Time) bool {
	y1, m1, d1 := a.Date()
	y2, m2, d2 := b.Date()
	return y1 == y2 && m1 == m2 && d1 == d2
}

// HandleDirectMessage обрабатывает просьбу о напоминании и локальные уточнения без Gemini.
// При direct=false (сообщение в группе без @упоминания и не reply боту) реагирует только на
// чистый ответ со временем к незавершённому черновику этого пользователя.
// Возвращает true, если сообщение обработано.
func HandleDirectMessage(db *sql.DB, messenger *tg.Messenger, pending *PendingStore, msg models.Message, botUsername string, direct bool, now time.Time) bool {
	if msg.Chat.ID == 0 || (msg.From != nil && msg.From.IsBot) {
		return false
	}
	text := strings.TrimSpace(msg.Text)
	if text == "" || strings.HasPrefix(text, "/") {
		return false
	}

	var userID int64
	if msg.From != nil {
		userID = msg.From.ID
	}

	var (
		parsed     *ParsedReminder
		match      FollowUpMatch
		ok         bool
		fromFollow bool
	)
	if pending != nil {
		match, ok = pending.ResolveFollowUp(msg, botUsername, direct, now)
		if ok {
			if match.Suppressed {
				return true
			}
			parsed = match.Parsed
			fromFollow = true
		}
	}
	if !ok {
		if !direct {
			return false
		}
		parsed, ok = ParseDirectRequest(text, botUsername, now)
		if !ok {
			if IsReminderRequest(text, botUsername) {
				messenger.SendMessage(msg.Chat.ID, UnclearReminderText, msg.ID)
				return true
			}
			return false
		}
	}

	if clarification, needClarify := ClarificationFor(parsed); needClarify {
		var draftSeq uint64
		if pending != nil && (parsed.NeedsTime || parsed.NeedsText) {
			draftSeq = pending.SaveDraft(msg.Chat.ID, userID, parsed, now)
		} else if pending != nil && !fromFollow && parsed.InPast {
			pending.Clear(msg.Chat.ID, userID)
		}
		if bot := messenger.Bot(); bot != nil {
			sentID, sendErr := tg.SendRaw(msg.Chat.ID, clarification, bot, msg.ID)
			if sendErr != nil {
				if pending != nil && draftSeq != 0 {
					pending.ClearDraft(msg.Chat.ID, userID, draftSeq)
				}
				return true
			}
			if pending != nil && draftSeq != 0 && sentID != 0 {
				pending.SetPromptMessageID(msg.Chat.ID, userID, draftSeq, sentID)
			}
			messenger.RecordOutgoingMemory(msg.Chat.ID, sentID, clarification)
		}
		return true
	}

	rem := Reminder{
		ChatID:      msg.Chat.ID,
		UserID:      userID,
		UserMention: UserMention(msg.From),
		Text:        parsed.Text,
		EventAt:     parsed.EventAt,
		RemindAt:    parsed.RemindAt,
		CreatedAt:   now,
	}
	id, err := Save(db, rem)
	if err != nil {
		match.Restore()
		log.Printf("HandleDirectMessage: save reminder error: %v", err)
		messenger.SendMessage(msg.Chat.ID, "Не получилось сохранить напоминание. Попробуй позже.", msg.ID)
		return true
	}

	confirm := FormatConfirmation(rem, now)
	bot := messenger.Bot()
	if bot == nil {
		if fromFollow {
			match.Commit()
		} else if pending != nil {
			pending.Clear(msg.Chat.ID, userID)
		}
		return true
	}
	sentID, sendErr := tg.SendRaw(msg.Chat.ID, confirm, bot, msg.ID)
	if sendErr != nil {
		if _, delErr := Delete(db, msg.Chat.ID, id); delErr != nil {
			log.Printf("HandleDirectMessage: rollback reminder %d error: %v", id, delErr)
		}
		match.Restore()
		return true
	}
	messenger.RecordOutgoingMemory(msg.Chat.ID, sentID, confirm)
	if fromFollow {
		match.Commit()
	} else if pending != nil {
		pending.Clear(msg.Chat.ID, userID)
	}
	return true
}

// Save сохраняет новое напоминание в базе данных.
func Save(db *sql.DB, r Reminder) (int64, error) {
	if db == nil {
		return 0, errors.New("db is nil")
	}
	text := normalizeReminderText(r.Text)
	if text == "" {
		return 0, errors.New("reminder text is empty")
	}
	createdAt := r.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now()
	}

	res, err := db.Exec(`
		INSERT INTO reminders (chat_id, user_id, user_mention, text, event_at, remind_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		r.ChatID,
		r.UserID,
		strings.TrimSpace(r.UserMention),
		text,
		r.EventAt.UTC().Format(storage.SQLiteTimestampLayout),
		r.RemindAt.UTC().Format(storage.SQLiteTimestampLayout),
		createdAt.UTC().Format(storage.SQLiteTimestampLayout),
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ListPending возвращает активные (ещё не отправленные) напоминания чата.
func ListPending(db *sql.DB, chatID int64) ([]Reminder, error) {
	if db == nil {
		return nil, errors.New("db is nil")
	}
	rows, err := db.Query(`
		SELECT id, chat_id, user_id, user_mention, text, event_at, remind_at, created_at
		FROM reminders
		WHERE chat_id = ? AND sent_at IS NULL
		ORDER BY remind_at ASC, id ASC`,
		chatID,
	)
	if err != nil {
		return nil, err
	}
	defer func() {
		if cerr := rows.Close(); cerr != nil {
			log.Printf("ListPendingReminders: close rows error: %v", cerr)
		}
	}()
	return scanReminders(rows)
}

// Delete удаляет активное напоминание по ID в рамках чата.
func Delete(db *sql.DB, chatID, id int64) (bool, error) {
	if db == nil {
		return false, errors.New("db is nil")
	}
	res, err := db.Exec(`DELETE FROM reminders WHERE id = ? AND chat_id = ? AND sent_at IS NULL`, id, chatID)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if affected > 0 {
		deliveredMu.Lock()
		delete(deliveredUnmarked, deliveredKey{db: db, id: id})
		deliveredMu.Unlock()
	}
	return affected > 0, nil
}

func loadDueReminders(db *sql.DB, now time.Time) ([]Reminder, error) {
	rows, err := db.Query(`
		SELECT id, chat_id, user_id, user_mention, text, event_at, remind_at, created_at
		FROM reminders
		WHERE sent_at IS NULL AND remind_at <= ?
		ORDER BY remind_at ASC, id ASC`,
		now.UTC().Format(storage.SQLiteTimestampLayout),
	)
	if err != nil {
		return nil, err
	}
	defer func() {
		if cerr := rows.Close(); cerr != nil {
			log.Printf("loadDueReminders: close rows error: %v", cerr)
		}
	}()
	return scanReminders(rows)
}

func scanReminders(rows *sql.Rows) ([]Reminder, error) {
	loc := Location()
	var list []Reminder
	for rows.Next() {
		var (
			r                               Reminder
			eventRaw, remindRaw, createdRaw string
		)
		if err := rows.Scan(&r.ID, &r.ChatID, &r.UserID, &r.UserMention, &r.Text, &eventRaw, &remindRaw, &createdRaw); err != nil {
			return nil, err
		}
		var err error
		if r.EventAt, err = parseSQLiteReminderTimestamp(eventRaw, loc); err != nil {
			return nil, fmt.Errorf("parse event_at for reminder %d: %w", r.ID, err)
		}
		if r.RemindAt, err = parseSQLiteReminderTimestamp(remindRaw, loc); err != nil {
			return nil, fmt.Errorf("parse remind_at for reminder %d: %w", r.ID, err)
		}
		if r.CreatedAt, err = parseSQLiteReminderTimestamp(createdRaw, loc); err != nil {
			r.CreatedAt = time.Time{}
		}
		list = append(list, r)
	}
	return list, rows.Err()
}

func parseSQLiteReminderTimestamp(raw string, loc *time.Location) (time.Time, error) {
	layouts := []string{
		storage.SQLiteTimestampLayout,
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.In(loc), nil
		}
	}
	return time.Time{}, fmt.Errorf("unsupported timestamp %q", raw)
}

// ProcessDue отправляет все напоминания, время которых уже наступило.
// Опциональный decorate добавляет короткую живую фразу в стиле бота с жёстким таймаутом,
// не задерживая доставку других напоминаний. При ошибке Telegram запись остаётся
// неотправленной и будет отправлена на следующей попытке без двойной отправки.
func ProcessDue(db *sql.DB, messenger *tg.Messenger, now time.Time, decorate PhraseGenerator) error {
	return processDue(db, messenger, now, decorate, reminderDecorateTimeout)
}

func processDue(db *sql.DB, messenger *tg.Messenger, now time.Time, decorate PhraseGenerator, decorateTimeout time.Duration) error {
	if db == nil || messenger == nil || messenger.Bot() == nil {
		return nil
	}
	reminderProcessMu.Lock()
	defer reminderProcessMu.Unlock()

	due, err := loadDueReminders(db, now)
	if err != nil {
		return fmt.Errorf("load due reminders: %w", err)
	}
	if len(due) == 0 {
		return nil
	}

	if decorate == nil || len(due) == 1 {
		var firstErr error
		for _, r := range due {
			if err := deliverReminder(db, messenger, r, now, decorate, decorateTimeout); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		return firstErr
	}

	// Несколько напоминаний с генерацией фразы доставляем параллельно,
	// чтобы медленный или зависший вызов LLM для одного не задерживал остальные.
	sem := make(chan struct{}, maxConcurrentDeliveries)
	var (
		wg       sync.WaitGroup
		errMu    sync.Mutex
		firstErr error
	)
	for _, r := range due {
		wg.Add(1)
		sem <- struct{}{}
		go func(rem Reminder) {
			defer wg.Done()
			defer func() { <-sem }()
			if err := deliverReminder(db, messenger, rem, now, decorate, decorateTimeout); err != nil {
				errMu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				errMu.Unlock()
			}
		}(r)
	}
	wg.Wait()
	return firstErr
}

func isReminderPending(db *sql.DB, id int64) (bool, error) {
	var exists int
	if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM reminders WHERE id = ? AND sent_at IS NULL)`, id).Scan(&exists); err != nil {
		return false, err
	}
	return exists == 1, nil
}

func markReminderSentWithRetry(db *sql.DB, id int64, sentAt time.Time) error {
	ts := sentAt.UTC().Format(storage.SQLiteTimestampLayout)
	var lastErr error
	for attempt := 0; attempt < markSentMaxAttempts; attempt++ {
		if attempt > 0 && markSentRetryDelay > 0 {
			time.Sleep(markSentRetryDelay)
		}
		if _, err := db.Exec(
			`UPDATE reminders SET sent_at = ? WHERE id = ? AND sent_at IS NULL`,
			ts, id,
		); err != nil {
			lastErr = err
			continue
		}
		return nil
	}
	return lastErr
}

func deliverReminder(db *sql.DB, messenger *tg.Messenger, r Reminder, now time.Time, decorate PhraseGenerator, decorateTimeout time.Duration) error {
	key := deliveredKey{db: db, id: r.ID}
	deliveredMu.Lock()
	pendingMark, alreadySent := deliveredUnmarked[key]
	deliveredMu.Unlock()
	if alreadySent {
		if err := markReminderSentWithRetry(db, r.ID, pendingMark.sentAt); err != nil {
			markErr := fmt.Errorf("mark already-sent reminder %d: %w", r.ID, err)
			log.Printf("ProcessDueReminders: %v", markErr)
			return markErr
		}
		deliveredMu.Lock()
		delete(deliveredUnmarked, key)
		deliveredMu.Unlock()
		log.Printf("Reminder #%d delivery persisted on retry (no duplicate Telegram send)", r.ID)
		if pendingMark.msgID != 0 {
			messenger.RecordOutgoingMemory(r.ChatID, pendingMark.msgID, pendingMark.text)
		}
		return nil
	}

	var text string
	if decorate != nil {
		decCtx, decCancel := context.WithTimeout(context.Background(), decorateTimeout)
		text = BuildNotification(decCtx, r, now, decorate)
		decCancel()
	} else {
		text = FormatNotification(r, now)
	}

	// Повторно проверяем актуальность записи перед отправкой: за время генерации
	// фразы пользователь мог удалить напоминание через /delreminder.
	stillPending, err := isReminderPending(db, r.ID)
	if err != nil {
		checkErr := fmt.Errorf("recheck reminder %d before send: %w", r.ID, err)
		log.Printf("ProcessDueReminders: %v", checkErr)
		return checkErr
	}
	if !stillPending {
		log.Printf("Reminder #%d was cancelled or already sent before delivery, skipping", r.ID)
		return nil
	}

	bot := messenger.Bot()
	ctx, cancel := context.WithTimeout(context.Background(), reminderSendTimeout)
	sent, err := bot.SendMessage(ctx, &telegram.SendMessageParams{
		ChatID: r.ChatID,
		Text:   text,
	})
	cancel()
	if err != nil {
		var requestErr *url.Error
		if errors.As(err, &requestErr) {
			err = requestErr.Err
		}
		sendErr := fmt.Errorf("send reminder %d: %w", r.ID, err)
		log.Printf("ProcessDueReminders: %v", sendErr)
		return sendErr
	}

	if err := markReminderSentWithRetry(db, r.ID, now); err != nil {
		msgID := 0
		if sent != nil {
			msgID = sent.ID
		}
		deliveredMu.Lock()
		deliveredUnmarked[key] = deliveredPendingMark{
			sentAt: now,
			msgID:  msgID,
			text:   text,
		}
		deliveredMu.Unlock()
		markErr := fmt.Errorf("mark reminder %d sent: %w", r.ID, err)
		log.Printf("ProcessDueReminders: %v", markErr)
		return markErr
	}
	log.Printf("Reminder #%d sent to chat ID %d: %s", r.ID, r.ChatID, text)
	if sent != nil {
		messenger.RecordOutgoingMemory(r.ChatID, sent.ID, text)
	}
	return nil
}

// StartRoutine запускает фоновый цикл проверки пользовательских напоминаний.
func StartRoutine(db *sql.DB, messenger *tg.Messenger, decorate PhraseGenerator) {
	go func() {
		for {
			if err := ProcessDue(db, messenger, time.Now(), decorate); err != nil {
				log.Printf("Reminder routine error: %v", err)
			}
			time.Sleep(reminderPollInterval)
		}
	}()
}

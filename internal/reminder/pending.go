package reminder

import (
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/go-telegram/bot/models"
)

const (
	pendingDraftTTL                 = 15 * time.Minute
	completedFollowUpSuppressWindow = 3 * time.Second
)

var (
	cancelReminderRe = regexp.MustCompile(`(?i)^(?:(?:ладно|ну|да|ой)[,\s]+)?(?:отмен[аиь]|отменить|не\s+надо|не\s+нужно|не\s+напоминай|забудь|забей|отставить|стоп|передумал[аи]?|неважно|не\s+важно|cancel|stop)(?:[,\s]+(?:плиз|плз|пожалуйста|спасибо))?$`)
	topicPrefixRe    = regexp.MustCompile(`(?i)^(?:про|о|об|обо|чтобы)\s+\S`)
	questionStartRe  = regexp.MustCompile(`(?i)^(?:как|кто|где|когда|почему|зачем|сколько|какой|какая|какие|какого|чей|чья|чьи|что\s+(?:за|такое|было|случилось|говорил|писал|нового|делаешь|там))(?:$|[^\p{L}\p{N}_])`)
)

type pendingKey struct {
	chatID int64
	userID int64
}

type pendingDraft struct {
	seq           uint64
	promptMsgID   int
	text          string
	hasDate       bool
	date          time.Time
	hasTime       bool
	hour          int
	minute        int
	relDuration   time.Duration
	exactTime     bool
	hasLead       bool
	lead          time.Duration
	needsTime     bool
	needsText     bool
	claiming      bool
	completed     bool
	completedWall time.Time
	createdAt     time.Time
}

// FollowUpMatch is returned when ResolveFollowUp matches an active pending draft.
// If the follow-up completes the reminder, the draft is marked in-flight in PendingStore
// so concurrent follow-ups cannot create duplicates or fall through to Gemini.
// Call Commit() once confirmation and memory writes succeed, or Restore() on failure.
type FollowUpMatch struct {
	Parsed     *ParsedReminder
	Suppressed bool
	commit     func()
	restore    func()
}

// Commit marks the claimed draft as completed so rapid or same-prompt duplicate follow-ups
// are suppressed instead of falling through to Gemini.
func (m FollowUpMatch) Commit() {
	if m.commit != nil {
		m.commit()
	}
}

// Restore releases the in-flight claim on the draft if persisting or sending confirmation failed.
func (m FollowUpMatch) Restore() {
	if m.restore != nil {
		m.restore()
	}
}

// PendingStore stores short-lived incomplete reminder drafts per (chatID, userID)
// so follow-up clarifications like "В 14:00" work locally without Gemini.
type PendingStore struct {
	mu      sync.Mutex
	nextSeq uint64
	drafts  map[pendingKey]pendingDraft
	ttl     time.Duration
}

// NewPendingStore creates an in-memory store for unfinished reminder clarifications.
func NewPendingStore() *PendingStore {
	return &PendingStore{
		drafts: make(map[pendingKey]pendingDraft),
		ttl:    pendingDraftTTL,
	}
}

// SaveDraft stores an incomplete parsed reminder for (chatID, userID) and returns
// its version token for attaching the clarification message ID or rolling back on send failure.
func (s *PendingStore) SaveDraft(chatID, userID int64, parsed *ParsedReminder, now time.Time) uint64 {
	if s == nil || parsed == nil || chatID == 0 || userID == 0 {
		return 0
	}
	if !parsed.NeedsTime && !parsed.NeedsText {
		return 0
	}
	// If neither topic nor time/date was provided, there is nothing partial to remember.
	if parsed.Text == "" && !parsed.HasDate && !parsed.HasTime && parsed.RelDuration == 0 {
		return 0
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneExpiredLocked(now)
	s.nextSeq++
	seq := s.nextSeq
	s.drafts[pendingKey{chatID: chatID, userID: userID}] = pendingDraft{
		seq:         seq,
		text:        parsed.Text,
		hasDate:     parsed.HasDate,
		date:        parsed.Date,
		hasTime:     parsed.HasTime,
		hour:        parsed.Hour,
		minute:      parsed.Minute,
		relDuration: parsed.RelDuration,
		exactTime:   parsed.ExactTime,
		hasLead:     parsed.HasLead,
		lead:        parsed.Lead,
		needsTime:   parsed.NeedsTime,
		needsText:   parsed.NeedsText,
		createdAt:   now,
	}
	return seq
}

// SetPromptMessageID records the Telegram message ID of the bot's clarification prompt
// on the draft identified by seq.
func (s *PendingStore) SetPromptMessageID(chatID, userID int64, seq uint64, msgID int) {
	if s == nil || chatID == 0 || userID == 0 || seq == 0 || msgID == 0 {
		return
	}
	key := pendingKey{chatID: chatID, userID: userID}
	s.mu.Lock()
	if d, ok := s.drafts[key]; ok && d.seq == seq {
		d.promptMsgID = msgID
		s.drafts[key] = d
	}
	s.mu.Unlock()
}

// ClearDraft removes the draft for (chatID, userID) only if it still matches seq.
func (s *PendingStore) ClearDraft(chatID, userID int64, seq uint64) {
	if s == nil || chatID == 0 || userID == 0 || seq == 0 {
		return
	}
	key := pendingKey{chatID: chatID, userID: userID}
	s.mu.Lock()
	if d, ok := s.drafts[key]; ok && d.seq == seq {
		delete(s.drafts, key)
	}
	s.mu.Unlock()
}

// Clear removes any pending clarification draft for (chatID, userID).
func (s *PendingStore) Clear(chatID, userID int64) {
	if s == nil || chatID == 0 || userID == 0 {
		return
	}
	s.mu.Lock()
	delete(s.drafts, pendingKey{chatID: chatID, userID: userID})
	s.mu.Unlock()
}

// ResolveFollowUp atomically tries to complete or cancel an active pending draft for (chatID, userID)
// using a follow-up message such as "В 14:00", "через 30 минут", or "Отмена".
// When direct is false (a group message without @mention or reply to bot), only
// clean time-only replies to a NeedsTime draft are accepted so normal chat is never hijacked.
func (s *PendingStore) ResolveFollowUp(msg models.Message, botUsername string, direct bool, now time.Time) (FollowUpMatch, bool) {
	if s == nil || msg.Chat.ID == 0 || msg.From == nil || msg.From.ID == 0 {
		return FollowUpMatch{}, false
	}

	rawText := strings.TrimSpace(msg.Text)
	if rawText == "" || strings.HasPrefix(rawText, "/") {
		return FollowUpMatch{}, false
	}
	cleaned := stripBotMention(rawText, botUsername)
	if cleaned == "" || strings.HasPrefix(cleaned, "/") {
		return FollowUpMatch{}, false
	}
	// A brand new reminder request should be parsed fresh instead of merged into an old draft.
	if IsReminderRequest(cleaned, "") {
		return FollowUpMatch{}, false
	}

	key := pendingKey{chatID: msg.Chat.ID, userID: msg.From.ID}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.pruneExpiredLocked(now)
	draft, exists := s.drafts[key]
	if !exists {
		return FollowUpMatch{}, false
	}

	loc := Location()
	nowLoc := now.In(loc)

	// Suppress duplicate follow-ups while the first resolution is in-flight, or right after
	// completion / replying to the same already-resolved prompt, so they don't fall through
	// to Gemini and create a second reminder from chat history.
	if draft.claiming || draft.completed {
		if draft.completed {
			samePromptReply := msg.ReplyToMessage != nil && draft.promptMsgID != 0 && msg.ReplyToMessage.ID == draft.promptMsgID
			recent := time.Since(draft.completedWall) < completedFollowUpSuppressWindow
			if !samePromptReply && !recent {
				return FollowUpMatch{}, false
			}
		}
		if matchesDraftFollowUp(draft, rawText, cleaned, botUsername, direct, msg.ReplyToMessage, nowLoc) {
			return FollowUpMatch{Suppressed: true}, true
		}
		return FollowUpMatch{}, false
	}

	if isCancelPhrase(cleaned) {
		delete(s.drafts, key)
		if direct {
			return FollowUpMatch{Parsed: &ParsedReminder{Cancelled: true}}, true
		}
		return FollowUpMatch{}, false
	}

	var (
		parsed *ParsedReminder
		ok     bool
	)
	if draft.needsTime && draft.text != "" {
		if msg.ReplyToMessage != nil && draft.promptMsgID != 0 &&
			msg.ReplyToMessage.ID != draft.promptMsgID && strings.TrimSpace(msg.ReplyToMessage.Text) != AskTimeText {
			return FollowUpMatch{}, false
		}
		parsed, ok = resolveTimeFollowUp(draft, cleaned, direct, nowLoc)
	} else if draft.needsText && direct && (draft.hasTime || draft.relDuration > 0) {
		hasMention := hasBotMention(rawText, botUsername)
		if !isLikelyTextFollowUp(draft, cleaned, hasMention, msg.ReplyToMessage) {
			// The user switched to an unrelated bot message/question; drop the stale NeedsText draft
			// so subsequent replies to the bot are not hijacked either.
			delete(s.drafts, key)
			return FollowUpMatch{}, false
		}
		parsed, ok = resolveTextFollowUp(draft, cleaned, nowLoc)
	}
	if !ok || parsed == nil {
		return FollowUpMatch{}, false
	}

	// A relative deadline fixed by the original request cannot be corrected by changing the topic.
	if parsed.InPast && draft.relDuration > 0 {
		delete(s.drafts, key)
	}
	// Other incomplete drafts can still be corrected by a new follow-up.
	if parsed.NeedsTime || parsed.NeedsText || parsed.InPast {
		return FollowUpMatch{Parsed: parsed}, true
	}

	// Mark the draft as in-flight so concurrent follow-ups cannot use it twice
	// or fall through to Gemini while DB persistence / Telegram sendMessage is in flight.
	draft.claiming = true
	s.drafts[key] = draft
	claimedSeq := draft.seq
	commit := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if cur, ok := s.drafts[key]; ok && cur.seq == claimedSeq {
			cur.claiming = false
			cur.completed = true
			cur.completedWall = time.Now()
			s.drafts[key] = cur
		}
	}
	restore := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if cur, ok := s.drafts[key]; ok && cur.seq == claimedSeq {
			cur.claiming = false
			s.drafts[key] = cur
		}
	}
	return FollowUpMatch{Parsed: parsed, commit: commit, restore: restore}, true
}

func matchesDraftFollowUp(draft pendingDraft, rawText, cleaned, botUsername string, direct bool, replyTo *models.Message, nowLoc time.Time) bool {
	if draft.needsTime && draft.text != "" {
		if replyTo != nil && draft.promptMsgID != 0 &&
			replyTo.ID != draft.promptMsgID && strings.TrimSpace(replyTo.Text) != AskTimeText {
			return false
		}
		p, ok := resolveTimeFollowUp(draft, cleaned, direct, nowLoc)
		return ok && p != nil
	}
	if draft.needsText && direct && (draft.hasTime || draft.relDuration > 0) {
		hasMention := hasBotMention(rawText, botUsername)
		if !isLikelyTextFollowUp(draft, cleaned, hasMention, replyTo) {
			return false
		}
		p, ok := resolveTextFollowUp(draft, cleaned, nowLoc)
		return ok && p != nil
	}
	return false
}

func isCancelPhrase(cleaned string) bool {
	trimmed := strings.TrimFunc(cleaned, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsPunct(r)
	})
	if trimmed == "" {
		return false
	}
	return cancelReminderRe.MatchString(trimmed)
}

func isLikelyTextFollowUp(draft pendingDraft, cleaned string, hasMention bool, replyTo *models.Message) bool {
	// Questions are never reminder topics (e.g. "@bot как дела?", "что нового?").
	if strings.Contains(cleaned, "?") {
		return false
	}
	// If the user explicitly replied to a message, accept only if it's our clarification prompt.
	if replyTo != nil {
		if draft.promptMsgID != 0 && replyTo.ID != draft.promptMsgID && strings.TrimSpace(replyTo.Text) != AskTextText {
			return false
		}
		if questionStartRe.MatchString(cleaned) && !topicPrefixRe.MatchString(cleaned) {
			return false
		}
		return true
	}
	// Fresh "@bot <text>" mention without replying to the prompt: require an explicit topic
	// preposition ("@bot про встречу", "@bot о созвоне", "@bot чтобы позвонить") so normal
	// mentions like "@bot как дела" or "@bot привет" fall through to chat.
	if hasMention {
		return topicPrefixRe.MatchString(cleaned)
	}
	if questionStartRe.MatchString(cleaned) && !topicPrefixRe.MatchString(cleaned) {
		return false
	}
	return true
}

func (s *PendingStore) pruneExpiredLocked(now time.Time) {
	for k, d := range s.drafts {
		if d.claiming {
			continue
		}
		if now.Sub(d.createdAt) > s.ttl {
			delete(s.drafts, k)
		}
	}
}

func resolveTimeFollowUp(draft pendingDraft, cleaned string, direct bool, nowLoc time.Time) (*ParsedReminder, bool) {
	if strings.Contains(cleaned, "?") || complexDateTimeRe.MatchString(cleaned) || explicitCalendarDateRe.MatchString(cleaned) {
		return nil, false
	}

	hasRel, relDur, relSpan, relValid := extractDuration(cleaned, relHoursMinsRe, relSingleRe)
	hasLead, leadDur, leadSpan, leadValid := extractDuration(cleaned, leadHoursMinsRe, leadSingleRe)
	clocks, shortDates, invalidClock := extractClocksAndShortDates(cleaned, nowLoc)
	if invalidClock {
		if direct {
			return &ParsedReminder{Text: draft.text, NeedsTime: true, HasDate: draft.hasDate, Date: draft.date}, true
		}
		return nil, false
	}

	var standaloneDays []span
	var standaloneDayWord string
	for _, m := range dayWordRe.FindAllStringSubmatchIndex(cleaned, -1) {
		s := span{start: m[2], end: m[3]}
		covered := false
		for _, c := range clocks {
			if s.start >= c.span.start && s.end <= c.span.end {
				covered = true
				break
			}
		}
		if !covered {
			standaloneDays = append(standaloneDays, s)
			if standaloneDayWord == "" {
				standaloneDayWord = strings.ToLower(cleaned[s.start:s.end])
			}
		}
	}

	if !hasRel && len(clocks) == 0 {
		return nil, false
	}

	// Ensure messages containing unrelated text (e.g. "@bot какая погода завтра в 15:00?"
	// or "я вчера в 14:00 ел пиццу") are never treated as a time-only clarification.
	removeSpans := make([]span, 0, 4)
	if hasRel {
		removeSpans = append(removeSpans, relSpan)
	}
	if hasLead {
		removeSpans = append(removeSpans, leadSpan)
	}
	for _, c := range clocks {
		removeSpans = append(removeSpans, c.span)
	}
	for _, d := range shortDates {
		removeSpans = append(removeSpans, d.span)
	}
	removeSpans = append(removeSpans, standaloneDays...)
	leftover := extractReminderTopic(cleaned, removeSpans)
	if leftover != "" {
		return nil, false
	}

	if hasRel {
		if !relValid {
			return &ParsedReminder{Text: draft.text, NeedsTime: true, HasDate: draft.hasDate, Date: draft.date}, true
		}
		sendAt := nowLoc.Add(relDur)
		return &ParsedReminder{
			Text:      draft.text,
			EventAt:   sendAt,
			RemindAt:  sendAt,
			ExactTime: true,
		}, true
	}

	c := clocks[0]
	var targetDate time.Time
	switch {
	case c.hasDay:
		targetDate = resolveClockDate(nowLoc, c.dayWord, time.Time{}, false)
	case len(shortDates) > 0 && shortDates[0].valid:
		targetDate = shortDates[0].date
	case standaloneDayWord != "":
		targetDate = resolveClockDate(nowLoc, standaloneDayWord, time.Time{}, false)
	case draft.hasDate:
		targetDate = draft.date
	default:
		targetDate = time.Date(nowLoc.Year(), nowLoc.Month(), nowLoc.Day(), 0, 0, 0, 0, nowLoc.Location())
	}

	target := clockOnDate(targetDate, c.hour, c.minute)
	if !target.After(nowLoc) {
		return &ParsedReminder{
			Text:      draft.text,
			EventAt:   target,
			RemindAt:  target,
			InPast:    true,
			ExactTime: true,
		}, true
	}

	effectiveLead := time.Duration(0)
	useLead := false
	if hasLead {
		if !leadValid {
			return &ParsedReminder{Text: draft.text, NeedsTime: true, HasDate: draft.hasDate, Date: draft.date}, true
		}
		effectiveLead = leadDur
		useLead = true
	} else if draft.hasLead {
		effectiveLead = draft.lead
		useLead = true
	}

	if useLead {
		remindAt := target.Add(-effectiveLead)
		if !remindAt.After(nowLoc) {
			return &ParsedReminder{
				Text:      draft.text,
				EventAt:   target,
				RemindAt:  remindAt,
				InPast:    true,
				ExactTime: false,
			}, true
		}
		return &ParsedReminder{
			Text:      draft.text,
			EventAt:   target,
			RemindAt:  remindAt,
			ExactTime: false,
		}, true
	}

	// Прямой ответ на «во сколько напомнить?» задаёт точное время отправки.
	return &ParsedReminder{
		Text:      draft.text,
		EventAt:   target,
		RemindAt:  target,
		ExactTime: true,
	}, true
}

func resolveTextFollowUp(draft pendingDraft, cleaned string, nowLoc time.Time) (*ParsedReminder, bool) {
	topic := extractReminderTopic(cleaned, nil)
	if topic == "" {
		return nil, false
	}

	if draft.relDuration > 0 {
		sendAt := draft.createdAt.Add(draft.relDuration).In(nowLoc.Location())
		return &ParsedReminder{
			Text:      topic,
			EventAt:   sendAt,
			RemindAt:  sendAt,
			InPast:    !sendAt.After(nowLoc),
			ExactTime: true,
		}, true
	}

	targetDate := draft.date
	if !draft.hasDate {
		targetDate = time.Date(nowLoc.Year(), nowLoc.Month(), nowLoc.Day(), 0, 0, 0, 0, nowLoc.Location())
	}
	target := clockOnDate(targetDate, draft.hour, draft.minute)
	if !target.After(nowLoc) {
		return &ParsedReminder{
			Text:      topic,
			EventAt:   target,
			RemindAt:  target,
			InPast:    true,
			ExactTime: draft.exactTime,
		}, true
	}

	remindAt := computeRemindAt(target, nowLoc, draft.exactTime)
	if draft.hasLead {
		remindAt = target.Add(-draft.lead)
		if !remindAt.After(nowLoc) {
			return &ParsedReminder{
				Text:      topic,
				EventAt:   target,
				RemindAt:  remindAt,
				InPast:    true,
				ExactTime: false,
			}, true
		}
	}
	return &ParsedReminder{
		Text:      topic,
		EventAt:   target,
		RemindAt:  remindAt,
		ExactTime: draft.exactTime,
	}, true
}

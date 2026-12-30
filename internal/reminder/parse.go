package reminder

import (
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// AskTextText — ответ, когда пользователь указал время, но не написал, о чём напомнить.
	AskTextText = "Эй, о чём напомнить?"
	// AskDetailsText — ответ, когда не указаны ни тема, ни время напоминания.
	AskDetailsText = "Эй, о чём и во сколько напомнить?"
	// CancelledReminderText — ответ, когда пользователь отменил незавершённое напоминание.
	CancelledReminderText = "Ок, отменил."
	// UnclearReminderText — ответ, когда просьба похожа на напоминание, но разобрать дату и время не удалось.
	UnclearReminderText = "Не разобрал дату и время напоминания. Напиши точнее, например: «напомни в 23:20 про калик» или «напомни через 30 минут ...»."
)

var (
	// Trigger words for a direct reminder request (Cyrillic word-bounded).
	reminderTriggerRe = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}_])((?:поставь|создай|сделай|запиши)\s+напоминани[ея]|напомни(?:-ка)?|напомните|напомнить)(?:$|[^\p{L}\p{N}_])`)
	// Negations right before a trigger (e.g. "не напоминай", "не надо напоминать").
	reminderNegationRe = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}_])не\s+(?:надо\s+|нужно\s+)?напомн`)
	// Recall-question words (e.g. "напомни как зовут...", "напомни кто выиграл...").
	reminderRecallQuestionRe = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}_])(?:как|кто|где|когда|почему|зачем|сколько|какой|какая|какие|какого|чей|чья|чьи|что\s+(?:за|такое|было|случилось|говорил|писал))(?:$|[^\p{L}\p{N}_])`)

	// Complex date/time expressions left to Gemini.
	complexDateTimeRe = regexp.MustCompile(
		`(?i)(?:^|[^\p{L}\p{N}_])(?:` +
			`январ\p{L}*|феврал\p{L}*|март\p{L}*|апрел\p{L}*|ма[йяею]|июн\p{L}*|июл\p{L}*|август\p{L}*|сентябр\p{L}*|октябр\p{L}*|ноябр\p{L}*|декабр\p{L}*|` +
			`понедельник\p{L}*|вторник\p{L}*|сред[ауеы]|четверг\p{L}*|пятниц\p{L}*|суббот\p{L}*|воскресень\p{L}*|выходн\p{L}*|` +
			`утром|дн[её]м|вечером|ночью|полночь|полдень|обед\p{L}*|с\s+утра|под\s+вечер|после\s+обеда|` +
			`через\s+(?:недел\p{L}*|месяц\p{L}*|день|дня|дней|\d+\s+дн\p{L}*|пар[уы]|несколько)|` +
			`на\s+следующ\p{L}*|в\s+конце\s+месяца|в\s+начале\s+месяца` +
			`)(?:$|[^\p{L}\p{N}_])`,
	)
	explicitCalendarDateRe = regexp.MustCompile(`(?:\b\d{1,2}[./]\d{1,2}[./]\d{2,4}\b|\b\d{4}-\d{2}-\d{2}\b|\b\d{1,2}/\d{1,2}\b)`)

	// Relative duration patterns ("через 1 час 30 минут", "через час 30 минут", "через 2 часа", "через полчаса").
	relHoursMinsRe = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}_])(через\s+(?:(\d+)\s*(?:часов|часа|час|ч\.?)|(час))\s*(?:и\s+)?(\d+)\s*(?:минут|минуты|минуту|мин\.?|м\.?))(?:$|[^\p{L}\p{N}_])`)
	relSingleRe    = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}_])(через\s+(?:(полтора\s+часа)|(полчаса)|(час)|(минуту)|(\d+)\s*(часов|часа|час|ч\.?|минут|минуты|минуту|мин\.?|м\.?)))(?:$|[^\p{L}\p{N}_])`)

	// Lead-time modifier patterns ("за 2 часа", "за час 30 минут", "за 30 минут", "за полчаса").
	leadHoursMinsRe = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}_])(за\s+(?:(\d+)\s*(?:часов|часа|час|ч\.?)|(час))\s*(?:и\s+)?(\d+)\s*(?:минут|минуты|минуту|мин\.?|м\.?))(?:$|[^\p{L}\p{N}_])`)
	leadSingleRe    = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}_])(за\s+(?:(полтора\s+часа)|(полчаса)|(час)|(минуту)|(\d+)\s*(часов|часа|час|ч\.?|минут|минуты|минуту|мин\.?|м\.?)))(?:$|[^\p{L}\p{N}_])`)

	// Day words.
	dayWordRe = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}_])(сегодня|завтра|послезавтра)(?:$|[^\p{L}\p{N}_])`)

	// Numeric candidate with optional leading day word, "ровно", and preposition ("в"/"к"/"на").
	// Trailing punctuation like "в 20:00." is allowed; dot-chained numbers like "20.12.2026" are filtered in code.
	clockOrDateRe = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}_])((?:(сегодня|завтра|послезавтра)\s+)?(?:(ровно)\s+)?(?:(в|к|на)\s+)?(\d{1,2})([:.])(\d{2}))`)

	// Filler words allowed between trigger and an explicit send time.
	fillerWordRe = regexp.MustCompile(`(?i)^(?:плиз|пожалуйста|плз|pls|please|мне|нам|сюда|в|чат|чате|по|братски|по-братски)$`)
)

type span struct {
	start int
	end   int
}

type clockMatch struct {
	span      span
	dayWord   string
	hasDay    bool
	exactWord bool
	prep      string
	sep       string
	hour      int
	minute    int
	valid     bool
}

type dateMatch struct {
	span  span
	date  time.Time // midnight in Asia/Yekaterinburg
	valid bool
}

// IsReminderRequest reports whether text looks like a direct reminder creation request
// (as opposed to a general chat message or recall question).
func IsReminderRequest(text, botUsername string) bool {
	cleaned := stripBotMention(text, botUsername)
	if cleaned == "" || reminderNegationRe.MatchString(cleaned) {
		return false
	}
	if !reminderTriggerRe.MatchString(cleaned) {
		return false
	}
	if reminderRecallQuestionRe.MatchString(cleaned) && !hasAnyTemporalHint(cleaned) {
		return false
	}
	return true
}

// ParseDirectRequest deterministically parses unambiguous direct reminder requests
// (HH:MM, HH.MM, "через N минут/часов", "за N минут/часов", сегодня/завтра/послезавтра, DD.MM)
// in Asia/Yekaterinburg.
// Returns (nil, false) for non-reminder messages or complex formulations that should go to Gemini.
func ParseDirectRequest(text, botUsername string, now time.Time) (*ParsedReminder, bool) {
	cleaned := stripBotMention(text, botUsername)
	if cleaned == "" || reminderNegationRe.MatchString(cleaned) {
		return nil, false
	}

	trigLoc := reminderTriggerRe.FindStringSubmatchIndex(cleaned)
	if trigLoc == nil {
		return nil, false
	}
	trigSpan := span{start: trigLoc[2], end: trigLoc[3]}

	// Complex dates/weekdays/fuzzy times stay with Gemini.
	if complexDateTimeRe.MatchString(cleaned) || explicitCalendarDateRe.MatchString(cleaned) {
		return nil, false
	}

	loc := Location()
	nowLoc := now.In(loc)

	// 1. Check relative duration ("через N минут/часов", "через час 30 минут").
	hasRel, relDur, relSpan, relValid := extractDuration(cleaned, relHoursMinsRe, relSingleRe)

	// 2. Check explicit lead-time modifier ("за 2 часа", "за 30 минут", "за час 30 минут").
	hasLead, leadDur, leadSpan, leadValid := extractDuration(cleaned, leadHoursMinsRe, leadSingleRe)

	// 3. Find all clock times and DD.MM short dates.
	clocks, shortDates, invalidClock := extractClocksAndShortDates(cleaned, nowLoc)
	if invalidClock {
		return &ParsedReminder{NeedsTime: true}, true
	}

	// 4. Find standalone day words outside already-matched spans.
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

	// If no temporal hints at all, make sure it's not a recall question ("напомни как зовут...").
	if !hasRel && len(clocks) == 0 && len(standaloneDays) == 0 && len(shortDates) == 0 {
		if reminderRecallQuestionRe.MatchString(cleaned) || strings.Contains(cleaned, "?") {
			return nil, false
		}
		topic := extractReminderTopic(cleaned, []span{trigSpan})
		if topic == "" {
			return &ParsedReminder{NeedsTime: true, NeedsText: true}, true
		}
		return &ParsedReminder{Text: topic, NeedsTime: true}, true
	}

	// Build list of spans to strip when extracting the reminder topic.
	removeSpans := []span{trigSpan}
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

	topic := extractReminderTopic(cleaned, removeSpans)

	// Resolve default date from standalone day word or DD.MM short date.
	defaultDate, hasDefaultDate := resolveDefaultDate(nowLoc, standaloneDayWord, shortDates)

	// Relative duration takes priority as explicit send time.
	if hasRel {
		if !relValid {
			return &ParsedReminder{Text: topic, NeedsTime: true, NeedsText: topic == ""}, true
		}
		if topic == "" {
			return &ParsedReminder{NeedsText: true, HasTime: true, RelDuration: relDur, ExactTime: true}, true
		}
		sendAt := nowLoc.Add(relDur)
		eventAt := sendAt
		if len(clocks) > 0 {
			evDay := resolveClockDate(nowLoc, clocks[0].dayWord, defaultDate, hasDefaultDate)
			evCandidate := clockOnDate(evDay, clocks[0].hour, clocks[0].minute)
			if evCandidate.After(sendAt) {
				eventAt = evCandidate
			}
		}
		return &ParsedReminder{
			Text:      topic,
			EventAt:   eventAt,
			RemindAt:  sendAt,
			ExactTime: true,
		}, true
	}

	// Date or day word without clock time (e.g. "напомни завтра про калик" or "напомни на 20.12 про встречу").
	if len(clocks) == 0 {
		parsed := &ParsedReminder{
			Text:      topic,
			NeedsTime: true,
			NeedsText: topic == "",
		}
		if hasDefaultDate {
			parsed.HasDate = true
			parsed.Date = defaultDate
		}
		if hasLead && leadValid {
			parsed.HasLead = true
			parsed.Lead = leadDur
		}
		return parsed, true
	}

	// Two clock times: explicit send time + event time (e.g. "напомни в 14:00 про калик в 20:00").
	if len(clocks) >= 2 {
		if topic == "" {
			return &ParsedReminder{NeedsText: true}, true
		}
		sendClock := clocks[0]
		eventClock := clocks[1]
		sendDate := resolveClockDate(nowLoc, sendClock.dayWord, defaultDate, hasDefaultDate)
		eventDate := resolveClockDate(nowLoc, eventClock.dayWord, sendDate, true)
		sendAt := clockOnDate(sendDate, sendClock.hour, sendClock.minute)
		eventAt := clockOnDate(eventDate, eventClock.hour, eventClock.minute)
		if !sendAt.After(nowLoc) {
			return &ParsedReminder{
				Text:      topic,
				EventAt:   eventAt,
				RemindAt:  sendAt,
				InPast:    true,
				ExactTime: true,
			}, true
		}
		if !eventAt.After(sendAt) {
			eventAt = sendAt
		}
		return &ParsedReminder{
			Text:      topic,
			EventAt:   eventAt,
			RemindAt:  sendAt,
			ExactTime: true,
		}, true
	}

	// Single clock time.
	c := clocks[0]
	targetDate := resolveClockDate(nowLoc, c.dayWord, defaultDate, hasDefaultDate)
	target := clockOnDate(targetDate, c.hour, c.minute)

	exactTime := c.exactWord || (!hasLead && isAdjacentToTrigger(cleaned, trigSpan, c.span, shortDates))

	if topic == "" {
		parsed := &ParsedReminder{
			NeedsText: true,
			HasDate:   c.hasDay || hasDefaultDate,
			Date:      targetDate,
			HasTime:   true,
			Hour:      c.hour,
			Minute:    c.minute,
			ExactTime: exactTime,
		}
		if hasLead && leadValid {
			parsed.HasLead = true
			parsed.Lead = leadDur
		}
		return parsed, true
	}
	if !target.After(nowLoc) {
		return &ParsedReminder{
			Text:      topic,
			EventAt:   target,
			RemindAt:  target,
			InPast:    true,
			ExactTime: exactTime,
		}, true
	}

	var remindAt time.Time
	if hasLead {
		if !leadValid {
			return &ParsedReminder{Text: topic, NeedsTime: true}, true
		}
		remindAt = target.Add(-leadDur)
		if !remindAt.After(nowLoc) {
			return &ParsedReminder{
				Text:      topic,
				EventAt:   target,
				RemindAt:  remindAt,
				InPast:    true,
				ExactTime: false,
			}, true
		}
	} else {
		remindAt = computeRemindAt(target, nowLoc, exactTime)
	}

	return &ParsedReminder{
		Text:      topic,
		EventAt:   target,
		RemindAt:  remindAt,
		ExactTime: exactTime,
	}, true
}

func extractDuration(text string, hoursMinsRe, singleRe *regexp.Regexp) (found bool, dur time.Duration, sp span, valid bool) {
	if m := hoursMinsRe.FindStringSubmatchIndex(text); m != nil {
		sp = span{start: m[2], end: m[3]}
		var h int
		var errH error
		if m[4] != -1 {
			h, errH = strconv.Atoi(text[m[4]:m[5]])
		} else if m[6] != -1 {
			h = 1
		}
		mins, errM := strconv.Atoi(text[m[8]:m[9]])
		if errH == nil && errM == nil && h >= 0 && mins >= 0 && (h > 0 || mins > 0) && h <= 24*365 {
			return true, time.Duration(h)*time.Hour + time.Duration(mins)*time.Minute, sp, true
		}
		return true, 0, sp, false
	}
	if m := singleRe.FindStringSubmatchIndex(text); m != nil {
		sp = span{start: m[2], end: m[3]}
		switch {
		case m[4] != -1: // полтора часа
			return true, 90 * time.Minute, sp, true
		case m[6] != -1: // полчаса
			return true, 30 * time.Minute, sp, true
		case m[8] != -1: // час
			return true, time.Hour, sp, true
		case m[10] != -1: // минуту
			return true, time.Minute, sp, true
		case m[12] != -1 && m[14] != -1:
			n, err := strconv.Atoi(text[m[12]:m[13]])
			unit := strings.ToLower(text[m[14]:m[15]])
			if err == nil && n > 0 {
				if strings.HasPrefix(unit, "ч") {
					if n <= 24*365 {
						return true, time.Duration(n) * time.Hour, sp, true
					}
				} else if n <= 60*24*365 {
					return true, time.Duration(n) * time.Minute, sp, true
				}
			}
		}
		return true, 0, sp, false
	}
	return false, 0, span{}, false
}

func extractClocksAndShortDates(text string, nowLoc time.Time) (clocks []clockMatch, dates []dateMatch, invalidClock bool) {
	for _, m := range clockOrDateRe.FindAllStringSubmatchIndex(text, -1) {
		fullStart, fullEnd := m[2], m[3]
		if !hasCleanNumericBoundaries(text, fullStart, fullEnd) {
			continue
		}

		cm := clockMatch{
			span:      span{start: fullStart, end: fullEnd},
			hasDay:    m[4] != -1,
			exactWord: m[6] != -1,
			sep:       text[m[12]:m[13]],
		}
		if cm.hasDay {
			cm.dayWord = strings.ToLower(text[m[4]:m[5]])
		}
		if m[8] != -1 {
			cm.prep = strings.ToLower(text[m[8]:m[9]])
		}
		first, err1 := strconv.Atoi(text[m[10]:m[11]])
		second, err2 := strconv.Atoi(text[m[14]:m[15]])
		if err1 != nil || err2 != nil {
			continue
		}

		// Distinguish DD.MM dates from HH.MM clock times:
		//   - "на 20.12" -> always a calendar date (Russian "на <date>"), never a clock time.
		//   - bare "20.12" (without "в"/"к"/"ровно"/day word and second part 1..12) -> calendar date.
		if cm.sep == "." && second >= 1 && second <= 12 && first >= 1 && first <= 31 {
			if cm.prep == "на" || (cm.prep == "" && !cm.hasDay && !cm.exactWord) {
				if d, ok := resolveShortCalendarDate(nowLoc, first, second); ok {
					dates = append(dates, dateMatch{span: cm.span, date: d, valid: true})
					continue
				}
			}
		}

		cm.hour = first
		cm.minute = second
		cm.valid = first >= 0 && first <= 23 && second >= 0 && second <= 59
		if !cm.valid {
			if cm.prep == "в" || cm.prep == "к" || cm.sep == ":" || cm.exactWord {
				return nil, nil, true
			}
			continue
		}
		clocks = append(clocks, cm)
	}
	return clocks, dates, false
}

// hasCleanNumericBoundaries ensures "20:00." (sentence-ending dot) is accepted,
// while chained versions/dates like "20.12.2026" or "1.23.45" or "20:00abc" are rejected.
func hasCleanNumericBoundaries(text string, start, end int) bool {
	if start > 0 {
		prev, _ := utf8.DecodeLastRuneInString(text[:start])
		if prev == '.' {
			return false
		}
	}
	if end < len(text) {
		next, size := utf8.DecodeRuneInString(text[end:])
		if unicode.IsLetter(next) || unicode.IsDigit(next) || next == '_' || next == ':' {
			return false
		}
		if next == '.' && end+size < len(text) {
			afterDot, _ := utf8.DecodeRuneInString(text[end+size:])
			if unicode.IsDigit(afterDot) {
				return false
			}
		}
	}
	return true
}

func resolveShortCalendarDate(nowLoc time.Time, day, month int) (time.Time, bool) {
	loc := nowLoc.Location()
	today := time.Date(nowLoc.Year(), nowLoc.Month(), nowLoc.Day(), 0, 0, 0, 0, loc)

	for _, year := range []int{nowLoc.Year(), nowLoc.Year() + 1} {
		cand := time.Date(year, time.Month(month), day, 0, 0, 0, 0, loc)
		if int(cand.Month()) != month || cand.Day() != day {
			continue
		}
		if !cand.Before(today) {
			return cand, true
		}
	}
	return time.Time{}, false
}

func resolveDefaultDate(nowLoc time.Time, standaloneDayWord string, shortDates []dateMatch) (time.Time, bool) {
	if len(shortDates) > 0 && shortDates[0].valid {
		return shortDates[0].date, true
	}
	if standaloneDayWord != "" {
		base := nowLoc.AddDate(0, 0, dayOffsetFor(standaloneDayWord, ""))
		return time.Date(base.Year(), base.Month(), base.Day(), 0, 0, 0, 0, nowLoc.Location()), true
	}
	return time.Date(nowLoc.Year(), nowLoc.Month(), nowLoc.Day(), 0, 0, 0, 0, nowLoc.Location()), false
}

func resolveClockDate(nowLoc time.Time, clockDayWord string, fallbackDate time.Time, hasFallback bool) time.Time {
	if clockDayWord != "" {
		base := nowLoc.AddDate(0, 0, dayOffsetFor(clockDayWord, ""))
		return time.Date(base.Year(), base.Month(), base.Day(), 0, 0, 0, 0, nowLoc.Location())
	}
	if hasFallback {
		return fallbackDate
	}
	return time.Date(nowLoc.Year(), nowLoc.Month(), nowLoc.Day(), 0, 0, 0, 0, nowLoc.Location())
}

func clockOnDate(date time.Time, hour, minute int) time.Time {
	return time.Date(date.Year(), date.Month(), date.Day(), hour, minute, 0, 0, date.Location())
}

func computeRemindAt(eventAt, nowLoc time.Time, exactTime bool) time.Time {
	if exactTime {
		return eventAt
	}
	remindAt := eventAt.Add(-LeadTime)
	if !remindAt.After(nowLoc) {
		// До события меньше 6 часов: напоминаем за час, либо в момент события, если остался час или меньше.
		if eventAt.Sub(nowLoc) > time.Hour {
			return eventAt.Add(-time.Hour)
		}
		return eventAt
	}
	return remindAt
}

func dayOffsetFor(primary, fallback string) int {
	word := primary
	if word == "" {
		word = fallback
	}
	switch word {
	case "завтра":
		return 1
	case "послезавтра":
		return 2
	default:
		return 0
	}
}

// isAdjacentToTrigger reports whether the clock expression directly modifies the reminder
// trigger verb ("напомни [плиз/мне] [20.12] в 23.20 ..." or "в 23.20 [20.12] напомни ..."),
// making it an explicit send time rather than an event time placed after the event topic.
func isAdjacentToTrigger(text string, trig, clock span, shortDates []dateMatch) bool {
	var lo, hi int
	if clock.start >= trig.end {
		lo, hi = trig.end, clock.start
	} else if trig.start >= clock.end {
		lo, hi = clock.end, trig.start
	} else {
		return false
	}

	between := stripDateSpansInRange(text, lo, hi, shortDates)
	for _, token := range strings.Fields(between) {
		cleaned := strings.TrimFunc(token, func(r rune) bool {
			return unicode.IsPunct(r) || unicode.IsSpace(r)
		})
		if cleaned == "" {
			continue
		}
		lower := strings.ToLower(cleaned)
		if lower == "сегодня" || lower == "завтра" || lower == "послезавтра" {
			continue
		}
		if fillerWordRe.MatchString(cleaned) {
			continue
		}
		return false
	}
	return true
}

func stripDateSpansInRange(text string, lo, hi int, dates []dateMatch) string {
	if len(dates) == 0 || lo >= hi {
		return text[lo:hi]
	}
	buf := []byte(text[lo:hi])
	for _, d := range dates {
		s := max(lo, d.span.start)
		e := min(hi, d.span.end)
		for i := s; i < e; i++ {
			buf[i-lo] = ' '
		}
	}
	return string(buf)
}

func hasBotMention(text, botUsername string) bool {
	if botUsername == "" {
		return false
	}
	mention := "@" + strings.TrimPrefix(strings.TrimSpace(botUsername), "@")
	for _, f := range strings.Fields(text) {
		trimmed := strings.TrimRight(f, ".,:;!?")
		if strings.EqualFold(trimmed, mention) {
			return true
		}
	}
	return false
}

func stripBotMention(text, botUsername string) string {
	cleaned := strings.TrimSpace(text)
	if cleaned == "" {
		return ""
	}
	if botUsername != "" {
		mention := "@" + strings.TrimPrefix(strings.TrimSpace(botUsername), "@")
		fields := strings.Fields(cleaned)
		kept := make([]string, 0, len(fields))
		for _, f := range fields {
			trimmed := strings.TrimRight(f, ".,:;!?")
			if strings.EqualFold(trimmed, mention) {
				continue
			}
			kept = append(kept, f)
		}
		cleaned = strings.Join(kept, " ")
	}
	return strings.Join(strings.Fields(cleaned), " ")
}

func hasAnyTemporalHint(text string) bool {
	return relHoursMinsRe.MatchString(text) ||
		relSingleRe.MatchString(text) ||
		leadHoursMinsRe.MatchString(text) ||
		leadSingleRe.MatchString(text) ||
		dayWordRe.MatchString(text) ||
		clockOrDateRe.MatchString(text) ||
		complexDateTimeRe.MatchString(text) ||
		explicitCalendarDateRe.MatchString(text)
}

func extractReminderTopic(text string, remove []span) string {
	mask := make([]bool, len(text))
	for _, s := range remove {
		for i := max(0, s.start); i < min(len(text), s.end); i++ {
			mask[i] = true
		}
	}

	var b strings.Builder
	b.Grow(len(text))
	for i := 0; i < len(text); i++ {
		if mask[i] {
			b.WriteByte(' ')
		} else {
			b.WriteByte(text[i])
		}
	}

	tokens := strings.Fields(b.String())

	for len(tokens) > 0 {
		word := strings.ToLower(strings.TrimFunc(tokens[0], func(r rune) bool {
			return unicode.IsPunct(r) || unicode.IsSpace(r)
		}))
		if word == "в" && len(tokens) > 1 {
			next := strings.ToLower(strings.TrimFunc(tokens[1], func(r rune) bool {
				return unicode.IsPunct(r) || unicode.IsSpace(r)
			}))
			if next == "чат" || next == "чате" {
				tokens = tokens[2:]
				continue
			}
		}
		switch word {
		case "", "про", "о", "об", "обо", "что", "чтобы", "до", "плиз", "пожалуйста", "плз", "pls", "please", "мне", "нам", "сюда", "ровно":
			tokens = tokens[1:]
		default:
			goto stripTrailing
		}
	}

stripTrailing:
	for len(tokens) > 0 {
		word := strings.ToLower(strings.TrimFunc(tokens[len(tokens)-1], func(r rune) bool {
			return unicode.IsPunct(r) || unicode.IsSpace(r)
		}))
		if (word == "чат" || word == "чате") && len(tokens) > 1 {
			prev := strings.ToLower(strings.TrimFunc(tokens[len(tokens)-2], func(r rune) bool {
				return unicode.IsPunct(r) || unicode.IsSpace(r)
			}))
			if prev == "в" {
				tokens = tokens[:len(tokens)-2]
				continue
			}
		}
		switch word {
		case "", "плиз", "пожалуйста", "плз", "pls", "please", "мне", "нам", "сюда", "по-братски":
			tokens = tokens[:len(tokens)-1]
		default:
			goto done
		}
	}

done:
	if len(tokens) == 0 {
		return ""
	}
	topic := strings.Join(tokens, " ")
	topic = strings.TrimFunc(topic, func(r rune) bool {
		return unicode.IsSpace(r) || r == ',' || r == ';' || r == ':' || r == '-' || r == '—' || r == '–'
	})
	topic = strings.TrimRight(topic, ".!?")
	return normalizeReminderText(topic)
}

// ClarificationFor returns the appropriate user-facing clarification when a ParsedReminder
// is incomplete or in the past. Returns ("", false) when the reminder is ready to save.
func ClarificationFor(p *ParsedReminder) (string, bool) {
	if p == nil {
		return "", false
	}
	switch {
	case p.Cancelled:
		return CancelledReminderText, true
	case p.NeedsTime && p.NeedsText:
		return AskDetailsText, true
	case p.NeedsTime:
		return AskTimeText, true
	case p.NeedsText:
		return AskTextText, true
	case p.InPast:
		return "⏰ Это время уже прошло.", true
	default:
		return "", false
	}
}

package gemini

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/denis1011101/super_cm_bot/internal/agentbus"
)

const (
	geminiMaxAttempts                  = 3
	geminiMaxTruncationRetriesPerModel = 1
	geminiMaxTruncationRetriesTotal    = 2
	geminiRetryBackoff                 = time.Second
	geminiAttemptTimeout               = 10 * time.Second
	geminiRequestTimeout               = 2 * time.Minute
	defaultGeminiModel                 = "gemini-4-hydrogen"
	defaultGeminiSearchModel           = "gemini-2.5-flash-lite"
)

var defaultGeminiPool = []string{
	"gemini-4-hydrogen",
	"gemini-3.8-flash",
	"gemini-3.6-flash",
	"gemini-3.5-flash-lite",
}

var (
	errEmptyResponse     = errors.New("empty response from Gemini")
	errTruncatedResponse = errors.New("truncated response from Gemini")
	errBlockedResponse   = errors.New("blocked response from Gemini")

	unclosedBotTagRe = regexp.MustCompile(`(?is)\[(?:SAVE|CMD|REMIND_AT|REMIND):[^\]]*$`)
	completeBotTagRe = regexp.MustCompile(`(?is)\[(?:SAVE|CMD|REMIND_AT|REMIND):[^\]]*\]`)

	obviousTwoLetterFragments = map[string]struct{}{
		"то": {}, "по": {}, "на": {}, "за": {}, "от": {}, "до": {},
		"из": {}, "об": {}, "во": {}, "ко": {}, "со": {}, "но": {},
		"ли": {}, "бы": {}, "же": {}, "ес": {}, "эт": {}, "бу": {},
		"мо": {}, "хо": {}, "ка": {}, "та": {}, "те": {}, "ту": {}, "ти": {},
		"to": {}, "of": {}, "in": {}, "on": {}, "at": {}, "by": {},
		"as": {}, "an": {}, "if": {}, "or": {}, "is": {}, "be": {},
		"th": {}, "wh": {},
	}

	validConsonantShortReplies = map[string]struct{}{
		"хз": {}, "тг": {}, "вк": {}, "пк": {}, "рф": {}, "дз": {},
		"кд": {}, "мб": {}, "хм": {}, "чс": {}, "хп": {}, "тд": {},
		"gg": {}, "np": {}, "gm": {}, "gn": {}, "ty": {},
	}

	blockedFinishReasons = map[string]struct{}{
		"SAFETY":                   {},
		"RECITATION":               {},
		"BLOCKLIST":                {},
		"PROHIBITED_CONTENT":       {},
		"SPII":                     {},
		"IMAGE_SAFETY":             {},
		"IMAGE_PROHIBITED_CONTENT": {},
		"IMAGE_RECITATION":         {},
	}

	danglingTrailingWords = map[string]struct{}{
		"в": {}, "во": {}, "к": {}, "ко": {}, "с": {}, "со": {},
		"о": {}, "об": {}, "обо": {}, "у": {}, "из": {}, "от": {},
		"под": {}, "над": {}, "при": {}, "про": {}, "для": {},
		"без": {}, "через": {}, "между": {}, "перед": {},
		"чтобы": {}, "если": {}, "хотя": {}, "потому": {},
		"и": {}, "или": {},
	}
)

type Request struct {
	SystemInstruction *Content  `json:"system_instruction,omitempty"`
	Contents          []Content `json:"contents"`
	Tools             []Tool    `json:"tools,omitempty"`
}

type Content struct {
	Parts []Part `json:"parts"`
}

type Part struct {
	Text string `json:"text"`
}

type Tool struct {
	// google_search используется в Gemini 2.x; google_search_retrieval был в Gemini 1.5
	GoogleSearch *struct{} `json:"google_search"`
}

type Response struct {
	Candidates     []ResponseCandidate `json:"candidates"`
	PromptFeedback *PromptFeedback     `json:"promptFeedback,omitempty"`
	UsageMetadata  *UsageMetadata      `json:"usageMetadata,omitempty"`
	ModelVersion   string              `json:"modelVersion,omitempty"`
	ResponseID     string              `json:"responseId,omitempty"`
}

type PromptFeedback struct {
	BlockReason string `json:"blockReason"`
}

type ResponseCandidate struct {
	Content struct {
		Parts []ResponsePart `json:"parts"`
	} `json:"content"`
	FinishReason string `json:"finishReason"`
}

type ResponsePart struct {
	Text    string `json:"text"`
	Thought bool   `json:"thought,omitempty"`
}

type UsageMetadata struct {
	PromptTokenCount     int `json:"promptTokenCount"`
	CandidatesTokenCount int `json:"candidatesTokenCount"`
	ThoughtsTokenCount   int `json:"thoughtsTokenCount"`
	TotalTokenCount      int `json:"totalTokenCount"`
}

type geminiTruncatedError struct {
	Reason string
}

func (e *geminiTruncatedError) Error() string {
	return fmt.Sprintf("%s (%s)", errTruncatedResponse.Error(), e.Reason)
}

func (e *geminiTruncatedError) Unwrap() error {
	return errTruncatedResponse
}

func geminiTruncatedResponseError(err error) *geminiTruncatedError {
	var truncErr *geminiTruncatedError
	if errors.As(err, &truncErr) {
		return truncErr
	}
	return nil
}

type geminiBlockedError struct {
	Reason string
}

func (e *geminiBlockedError) Error() string {
	return fmt.Sprintf("%s (%s)", errBlockedResponse.Error(), e.Reason)
}

func (e *geminiBlockedError) Unwrap() error {
	return errBlockedResponse
}

func geminiBlockedResponseError(err error) *geminiBlockedError {
	var blockedErr *geminiBlockedError
	if errors.As(err, &blockedErr) {
		return blockedErr
	}
	return nil
}

func isBlockedFinishReason(reason string) bool {
	_, ok := blockedFinishReasons[strings.ToUpper(strings.TrimSpace(reason))]
	return ok
}

func isExplicitPromptBlock(blockReason string) bool {
	reason := strings.ToUpper(strings.TrimSpace(blockReason))
	return reason != "" && reason != "BLOCK_REASON_UNSPECIFIED"
}

func (a *Agent) callLLM(ctx context.Context, systemPrompt, userPrompt, searchQuery string, useSearch bool) (string, error) {
	if len(a.apiKeys) == 0 {
		const missingKey = "configure GEMINI_API_KEY or GEMINI_API_KEYS"
		a.publishStatus(agentbus.HealthDown, agentbus.QuotaUnknown, agentbus.ErrConfig, missingKey)
		return "", errors.New(missingKey)
	}
	ctx, cancel := context.WithTimeout(ctx, geminiRequestTimeout)
	defer cancel()
	keys := &geminiKeyRotation{
		exhausted:              make(map[geminiKeyRoute]error),
		modelTruncationRetries: make(map[string]int),
	}

	reqData := Request{
		SystemInstruction: &Content{
			Parts: []Part{{Text: systemPrompt}},
		},
		Contents: []Content{
			{Parts: []Part{{Text: userPrompt}}},
		},
	}

	if useSearch && a.search != nil && a.searchModel != "" && !skipsGoogleSearch(a.searchModel) {
		searchReq, err := a.search.BuildRequest(ctx, searchQuery)
		if err != nil {
			log.Printf("Agent.callLLM: search adapter error: %v", err)
		} else if searchReq != nil && len(searchReq.Tools) > 0 {
			reqData.Tools = searchReq.Tools
			reply, err := a.generateContentForModel(ctx, a.searchModel, reqData, keys, false)
			if err == nil {
				log.Printf("Agent.callLLM: answered by search model %s", a.searchModel)
				a.publishStatus(agentbus.HealthOK, agentbus.QuotaOK, agentbus.ErrNone, "answered by "+a.searchModel)
				return reply, nil
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				if errors.Is(ctxErr, context.DeadlineExceeded) {
					a.publishClassified(ctxErr)
				}
				return "", ctxErr
			}
			if geminiBlockedResponseError(err) != nil {
				return "", err
			}
			log.Printf("Agent.callLLM: search request on %s FAILED, falling back to %s without tools: %v", a.searchModel, a.model, err)
			reqData.SystemInstruction.Parts[0].Text += "\n\nПримечание: поиск в интернете сейчас недоступен, ответь только по тем данным, в которых уверен, и честно скажи, если актуальной информации нет."
		}
	}

	reqData.Tools = nil
	reply, err := a.generateContentWithFallback(ctx, reqData, keys)
	if err != nil && !errors.Is(err, context.Canceled) && geminiBlockedResponseError(err) == nil {
		a.publishClassified(err)
	}
	return reply, err
}

func (a *Agent) generateContentWithFallback(ctx context.Context, reqData Request, keys *geminiKeyRotation) (string, error) {
	models := append([]string{a.model}, a.fallbackModels...)

	var lastErr error
	for _, model := range models {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		reply, err := a.generateContentForModel(ctx, model, reqData, keys, true)
		if err == nil {
			if model != a.model {
				log.Printf("Agent.callLLM: answered by fallback model %s (primary %s)", model, a.model)
			} else {
				log.Printf("Agent.callLLM: answered by model %s", model)
			}
			a.publishStatus(agentbus.HealthOK, agentbus.QuotaOK, agentbus.ErrNone, "answered by "+model)
			return reply, nil
		}
		lastErr = err
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}

		switch {
		case isGeminiTimeout(err):
			log.Printf("Agent.callLLM: model %s timed out, switching to next model", model)
		case isModelUnavailableGeminiError(err):
			log.Printf("Agent.callLLM: model %s unavailable (404), switching to next model: %v", model, err)
		case errors.Is(err, errEmptyResponse):
			log.Printf("Agent.callLLM: model %s returned empty response, switching to next model", model)
		case geminiTruncatedResponseError(err) != nil:
			log.Printf("Agent.callLLM: model %s returned truncated response, switching to next model: %v", model, err)
		case geminiRateLimitError(err) != nil:
			log.Printf("Agent.callLLM: all keys rate limited on %s", model)
		case isRetryableGeminiError(err):
		default:
			return "", err
		}
	}
	return "", lastErr
}

func defaultGeminiRetryDelay(attempt int) time.Duration {
	return geminiRetryBackoff << attempt
}

func sleepWithContext(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// geminiAPIError is a non-200 answer from the Google API.
type geminiAPIError struct {
	StatusCode int
	Body       string
}

func (e *geminiAPIError) Error() string {
	return fmt.Sprintf("google API error (status %d)", e.StatusCode)
}

func isGeminiTimeout(err error) bool {
	var netErr net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout())
}

// isRetryableGeminiError reports whether repeating the same request may help:
// overload and other temporary server-side failures, plus network hiccups.
func isRetryableGeminiError(err error) bool {
	if errors.Is(err, context.Canceled) || isGeminiTimeout(err) {
		return false
	}

	var apiErr *geminiAPIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusInternalServerError,
			http.StatusBadGateway,
			http.StatusServiceUnavailable,
			http.StatusGatewayTimeout:
			return true
		default:
			return false
		}
	}

	var netErr net.Error
	return errors.As(err, &netErr)
}

func isModelUnavailableGeminiError(err error) bool {
	var apiErr *geminiAPIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode == http.StatusNotFound
	}
	return false
}

func (a *Agent) executeGenerateContentWithModel(ctx context.Context, model, apiKey string, reqData Request) (string, error) {
	bContent, err := json.Marshal(reqData)
	if err != nil {
		return "", fmt.Errorf("marshal gemini request: %w", err)
	}

	attemptCtx := ctx
	var cancel context.CancelFunc
	if a.attemptTimeout > 0 {
		attemptCtx, cancel = context.WithTimeout(ctx, a.attemptTimeout)
		defer cancel()
	}

	req, err := http.NewRequestWithContext(attemptCtx, "POST", a.generateContentURL(model), bytes.NewReader(bContent))
	if err != nil {
		return "", fmt.Errorf("build gemini request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", apiKey)

	start := time.Now()
	resp, err := a.client.Do(req)
	if err != nil {
		err = normalizeAttemptTimeoutErr(ctx, attemptCtx, err)
		logGeminiAttempt(geminiAttemptLog{
			model:    model,
			duration: time.Since(start),
			outcome:  transportErrorOutcome(err),
		})
		return "", err
	}
	defer func() {
		if cerr := resp.Body.Close(); cerr != nil {
			log.Printf("Agent.executeGenerateContentWithModel: resp.Body.Close error: %v", cerr)
		}
	}()

	body, err := io.ReadAll(resp.Body)
	duration := time.Since(start)
	if err != nil {
		err = normalizeAttemptTimeoutErr(ctx, attemptCtx, err)
		logGeminiAttempt(geminiAttemptLog{
			model:    model,
			status:   resp.StatusCode,
			duration: duration,
			outcome:  transportErrorOutcome(err),
		})
		return "", fmt.Errorf("read gemini response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		logGeminiAttempt(geminiAttemptLog{
			model:    model,
			status:   resp.StatusCode,
			duration: duration,
			outcome:  "http_error",
		})
		return "", &geminiAPIError{StatusCode: resp.StatusCode, Body: string(body)}
	}

	parsed := parseGeminiResponse(body)
	entry := geminiAttemptLog{
		model:        model,
		status:       resp.StatusCode,
		duration:     duration,
		finishReason: parsed.FinishReason,
		totalParts:   parsed.TotalParts,
		visibleParts: parsed.VisibleParts,
		thoughtParts: parsed.ThoughtParts,
		usage:        parsed.Usage,
	}

	if parsed.BlockReason != "" {
		entry.outcome = "blocked"
		entry.reason = parsed.BlockReason
		logGeminiAttempt(entry)
		return "", &geminiBlockedError{Reason: parsed.BlockReason}
	}

	cleaned := cleanLLMReply(parsed.Text)
	if cleaned == "" {
		entry.outcome = "empty"
		logGeminiAttempt(entry)
		return "", errEmptyResponse
	}
	if reason := detectTruncation(cleaned, parsed.FinishReason); reason != "" {
		entry.outcome = "truncated"
		entry.reason = reason
		logGeminiAttempt(entry)
		return "", &geminiTruncatedError{Reason: reason}
	}

	entry.outcome = "ok"
	logGeminiAttempt(entry)
	return parsed.Text, nil
}

type geminiParsedResponse struct {
	Text         string
	FinishReason string
	BlockReason  string
	TotalParts   int
	VisibleParts int
	ThoughtParts int
	Usage        UsageMetadata
}

func parseGeminiResponse(body []byte) geminiParsedResponse {
	var parsed geminiParsedResponse
	var gr Response
	if err := json.Unmarshal(body, &gr); err == nil {
		if gr.UsageMetadata != nil {
			parsed.Usage = *gr.UsageMetadata
		}
		if gr.PromptFeedback != nil && isExplicitPromptBlock(gr.PromptFeedback.BlockReason) {
			parsed.BlockReason = "prompt_feedback:" + strings.ToUpper(strings.TrimSpace(gr.PromptFeedback.BlockReason))
		}
		if len(gr.Candidates) > 0 {
			cand := gr.Candidates[0]
			parsed.FinishReason = strings.TrimSpace(cand.FinishReason)
			if parsed.BlockReason == "" && isBlockedFinishReason(parsed.FinishReason) {
				parsed.BlockReason = "finish_reason:" + strings.ToUpper(parsed.FinishReason)
			}
			parsed.TotalParts = len(cand.Content.Parts)
			if parsed.TotalParts > 0 {
				var b strings.Builder
				for _, part := range cand.Content.Parts {
					if part.Thought {
						parsed.ThoughtParts++
						continue
					}
					if part.Text == "" {
						continue
					}
					parsed.VisibleParts++
					b.WriteString(part.Text)
				}
				parsed.Text = strings.TrimSpace(b.String())
				return parsed
			}
		}
		if parsed.BlockReason != "" || gr.PromptFeedback != nil || gr.UsageMetadata != nil || gr.ModelVersion != "" || gr.ResponseID != "" {
			return parsed
		}
	}

	if s := parseTextFromGenericResponse(body); s != "" {
		parsed.Text = s
		if parsed.VisibleParts == 0 {
			parsed.VisibleParts = 1
		}
		if parsed.TotalParts == 0 {
			parsed.TotalParts = 1
		}
	}
	return parsed
}

func normalizeAttemptTimeoutErr(parentCtx, attemptCtx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(attemptCtx.Err(), context.DeadlineExceeded) && parentCtx.Err() == nil && !isGeminiTimeout(err) {
		return fmt.Errorf("%w: %v", context.DeadlineExceeded, err)
	}
	return err
}

func transportErrorOutcome(err error) string {
	switch {
	case isGeminiTimeout(err):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	default:
		return "net_error"
	}
}

type geminiAttemptLog struct {
	model        string
	status       int
	duration     time.Duration
	finishReason string
	totalParts   int
	visibleParts int
	thoughtParts int
	usage        UsageMetadata
	outcome      string
	reason       string
}

func logGeminiAttempt(entry geminiAttemptLog) {
	finishReason := entry.finishReason
	if finishReason == "" {
		finishReason = "none"
	}
	duration := entry.duration.Round(time.Millisecond)
	if entry.reason != "" {
		log.Printf(
			"Agent.callLLM: model=%s status=%d duration=%s finish_reason=%s parts=%d visible_parts=%d thought_parts=%d prompt_tokens=%d candidates_tokens=%d thought_tokens=%d total_tokens=%d outcome=%s reason=%s",
			entry.model,
			entry.status,
			duration,
			finishReason,
			entry.totalParts,
			entry.visibleParts,
			entry.thoughtParts,
			entry.usage.PromptTokenCount,
			entry.usage.CandidatesTokenCount,
			entry.usage.ThoughtsTokenCount,
			entry.usage.TotalTokenCount,
			entry.outcome,
			entry.reason,
		)
		return
	}
	log.Printf(
		"Agent.callLLM: model=%s status=%d duration=%s finish_reason=%s parts=%d visible_parts=%d thought_parts=%d prompt_tokens=%d candidates_tokens=%d thought_tokens=%d total_tokens=%d outcome=%s",
		entry.model,
		entry.status,
		duration,
		finishReason,
		entry.totalParts,
		entry.visibleParts,
		entry.thoughtParts,
		entry.usage.PromptTokenCount,
		entry.usage.CandidatesTokenCount,
		entry.usage.ThoughtsTokenCount,
		entry.usage.TotalTokenCount,
		entry.outcome,
	)
}

// detectTruncation identifies clearly cut-off LLM replies while preserving
// valid short chat answers such as "Да", "Нет", "Ок", "42", or emojis.
func detectTruncation(rawText, finishReason string) string {
	finishReason = strings.TrimSpace(finishReason)
	if finishReason != "" && !strings.EqualFold(finishReason, "STOP") {
		return "finish_reason:" + finishReason
	}
	if unclosedBotTagRe.MatchString(rawText) {
		return "unclosed_tag"
	}

	hasCompleteTag := completeBotTagRe.MatchString(rawText)
	visible := strings.TrimSpace(completeBotTagRe.ReplaceAllString(rawText, ""))
	if visible == "" {
		if hasCompleteTag {
			return ""
		}
		return "empty"
	}

	if strings.Count(visible, "«") > strings.Count(visible, "»") {
		return "unclosed_quote"
	}

	lastRune, lastSize := utf8.DecodeLastRuneInString(visible)
	prevText := visible[:len(visible)-lastSize]
	prevRune, _ := utf8.DecodeLastRuneInString(prevText)

	switch lastRune {
	case ',', ';':
		return "dangling_punctuation"
	case ':':
		if len(prevText) > 0 && (unicode.IsLetter(prevRune) || unicode.IsDigit(prevRune)) {
			return "dangling_punctuation"
		}
	case '—', '–', '-':
		if len(prevText) > 0 && (unicode.IsSpace(prevRune) || unicode.IsLetter(prevRune)) {
			return "dangling_punctuation"
		}
	}

	if isLettersOnly(visible) {
		runeCount := utf8.RuneCountInString(visible)
		lower := strings.ToLower(visible)
		if runeCount == 1 {
			if lower != "я" {
				return "short_fragment"
			}
			return ""
		}
		if runeCount == 2 {
			if isObviousTwoLetterFragment(lower) {
				return "short_fragment"
			}
			return ""
		}
	}

	if unicode.IsLetter(lastRune) {
		words := strings.Fields(visible)
		if len(words) >= 2 {
			lastWord := strings.ToLower(words[len(words)-1])
			prevWord := strings.ToLower(strings.TrimRight(words[len(words)-2], ",.;:!?"))
			if _, ok := danglingTrailingWords[lastWord]; ok {
				return "dangling_word"
			}
			if (prevWord == "потому" && lastWord == "что") || (prevWord == "так" && lastWord == "как") {
				return "dangling_word"
			}
		}
	}

	return ""
}

func isLettersOnly(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsLetter(r) {
			return false
		}
	}
	return true
}

func isObviousTwoLetterFragment(lower string) bool {
	if _, ok := obviousTwoLetterFragments[lower]; ok {
		return true
	}
	if _, ok := validConsonantShortReplies[lower]; ok {
		return false
	}
	return !hasVowel(lower)
}

func hasVowel(lower string) bool {
	for _, r := range lower {
		switch r {
		case 'а', 'е', 'ё', 'и', 'о', 'у', 'ы', 'э', 'ю', 'я',
			'a', 'e', 'i', 'o', 'u', 'y':
			return true
		}
	}
	return false
}

func (a *Agent) generateContentURL(model string) string {
	return a.apiBaseURL + "/v1beta/models/" + model + ":generateContent"
}

func resolveGeminiModel(raw string) string {
	m := normalizeGeminiModel(raw)
	if m == "" {
		return defaultGeminiModel
	}
	return m
}

// resolveGeminiSearchModel returns the model used when a search intent is
// detected. If disabled is true, search routing is turned off (""). If raw is
// empty, it defaults to defaultGeminiSearchModel; an invalid non-empty value
// disables search routing instead of falling back to a non-search model.
func resolveGeminiSearchModel(raw string, disabled bool) string {
	if disabled {
		return ""
	}
	if strings.TrimSpace(raw) == "" {
		return defaultGeminiSearchModel
	}
	m := normalizeGeminiModel(raw)
	if m == "" {
		log.Printf("resolveGeminiSearchModel: invalid GEMINI_SEARCH_MODEL %q, disabling search routing", raw)
		return ""
	}
	return m
}

// defaultGeminiFallbacks returns the remaining models from defaultGeminiPool
// rotated around the primary model. If primary is outside defaultGeminiPool,
// no default fallbacks are assumed.
func defaultGeminiFallbacks(primary string) []string {
	idx := -1
	for i, m := range defaultGeminiPool {
		if m == primary {
			idx = i
			break
		}
	}
	if idx == -1 {
		return nil
	}
	n := len(defaultGeminiPool)
	fallbacks := make([]string, 0, n-1)
	for i := 1; i < n; i++ {
		fallbacks = append(fallbacks, defaultGeminiPool[(idx+i)%n])
	}
	return fallbacks
}

func normalizeGeminiFallbackModels(primary string, models []string) []string {
	seen := map[string]bool{primary: true}
	var out []string
	for _, model := range models {
		model = normalizeGeminiModel(model)
		if model == "" || seen[model] {
			continue
		}
		seen[model] = true
		out = append(out, model)
	}
	return out
}

func normalizeGeminiModel(model string) string {
	model = strings.TrimSpace(model)
	if model == "" {
		return ""
	}
	model = strings.TrimPrefix(model, "models/")
	model = strings.TrimSuffix(model, "-latest")
	if !strings.HasPrefix(model, "gemini-") {
		return ""
	}
	return model
}

// cleanLLMReply strips hallucinated tool_code / code blocks that Gemini
// sometimes outputs instead of using grounding internally.
func cleanLLMReply(raw string) string {
	s := strings.TrimSpace(raw)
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
		s = strings.TrimSpace(s[:start] + s[start+3+end+3:])
	}
	s = strings.ReplaceAll(s, "tool_code", "")
	return strings.TrimSpace(s)
}

func parseTextFromGenericResponse(b []byte) string {
	var out map[string]interface{}
	if err := json.Unmarshal(b, &out); err != nil {
		return ""
	}
	if t, ok := out["text"].(string); ok && strings.TrimSpace(t) != "" {
		return strings.TrimSpace(t)
	}
	if choices, ok := out["choices"].([]interface{}); ok && len(choices) > 0 {
		if ch, ok := choices[0].(map[string]interface{}); ok {
			if txt, ok := ch["text"].(string); ok && strings.TrimSpace(txt) != "" {
				return strings.TrimSpace(txt)
			}
		}
	}
	if cands, ok := out["candidates"].([]interface{}); ok {
		if len(cands) > 0 {
			if c0, ok := cands[0].(map[string]interface{}); ok {
				if content, ok := c0["content"].(map[string]interface{}); ok {
					if parts, ok := content["parts"].([]interface{}); ok {
						var sb strings.Builder
						for _, rawPart := range parts {
							part, ok := rawPart.(map[string]interface{})
							if !ok {
								continue
							}
							if thought, _ := part["thought"].(bool); thought {
								continue
							}
							if txt, ok := part["text"].(string); ok && txt != "" {
								sb.WriteString(txt)
							}
						}
						return strings.TrimSpace(sb.String())
					}
				}
				if outStr, ok := c0["output"].(string); ok && strings.TrimSpace(outStr) != "" {
					return strings.TrimSpace(outStr)
				}
				if contStr, ok := c0["content"].(string); ok && strings.TrimSpace(contStr) != "" {
					return strings.TrimSpace(contStr)
				}
			}
		}
		return ""
	}
	if outputs, ok := out["output"].([]interface{}); ok && len(outputs) > 0 {
		if o0, ok := outputs[0].(map[string]interface{}); ok {
			if cont, ok := o0["content"].([]interface{}); ok && len(cont) > 0 {
				if c0, ok := cont[0].(map[string]interface{}); ok {
					if txt, ok := c0["text"].(string); ok && strings.TrimSpace(txt) != "" {
						return strings.TrimSpace(txt)
					}
				}
			}
		}
	}
	for _, serviceKey := range []string{"promptFeedback", "usageMetadata", "modelVersion", "responseId", "error"} {
		if _, exists := out[serviceKey]; exists {
			return ""
		}
	}
	if s := strings.TrimSpace(string(b)); s != "" {
		return s
	}
	return ""
}

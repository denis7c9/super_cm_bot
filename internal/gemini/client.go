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
	"strings"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/agentbus"
)

const (
	geminiMaxAttempts        = 3
	geminiRetryBackoff       = time.Second
	geminiRequestTimeout     = 2 * time.Minute
	defaultGeminiModel       = "gemini-4-hydrogen"
	defaultGeminiSearchModel = "gemini-2.5-flash-lite"
)

var defaultGeminiPool = []string{
	"gemini-4-hydrogen",
	"gemini-3.8-flash",
	"gemini-3.6-flash",
	"gemini-3.5-flash-lite",
}

var errEmptyResponse = errors.New("empty response from Gemini")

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
	Candidates []struct {
		Content struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"content"`
	} `json:"candidates"`
}

func (a *Agent) callLLM(ctx context.Context, systemPrompt, userPrompt, searchQuery string, useSearch bool) (string, error) {
	if len(a.apiKeys) == 0 {
		const missingKey = "configure GEMINI_API_KEY or GEMINI_API_KEYS"
		a.publishStatus(agentbus.HealthDown, agentbus.QuotaUnknown, agentbus.ErrConfig, missingKey)
		return "", errors.New(missingKey)
	}
	ctx, cancel := context.WithTimeout(ctx, geminiRequestTimeout)
	defer cancel()
	keys := &geminiKeyRotation{exhausted: make(map[geminiKeyRoute]error)}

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
			log.Printf("Agent.callLLM: search request on %s FAILED, falling back to %s without tools: %v", a.searchModel, a.model, err)
			reqData.SystemInstruction.Parts[0].Text += "\n\nПримечание: поиск в интернете сейчас недоступен, ответь только по тем данным, в которых уверен, и честно скажи, если актуальной информации нет."
		}
	}

	reqData.Tools = nil
	reply, err := a.generateContentWithFallback(ctx, reqData, keys)
	if err != nil && !errors.Is(err, context.Canceled) {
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
	return fmt.Sprintf("google API error (status %d): %s", e.StatusCode, e.Body)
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

	req, err := http.NewRequestWithContext(ctx, "POST", a.generateContentURL(model), bytes.NewReader(bContent))
	if err != nil {
		return "", fmt.Errorf("build gemini request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", apiKey)

	resp, err := a.client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() {
		if cerr := resp.Body.Close(); cerr != nil {
			log.Printf("Agent.executeGenerateContentWithModel: resp.Body.Close error: %v", cerr)
		}
	}()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read gemini response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", &geminiAPIError{StatusCode: resp.StatusCode, Body: string(body)}
	}

	var gr Response
	if err := json.Unmarshal(body, &gr); err == nil && len(gr.Candidates) > 0 && len(gr.Candidates[0].Content.Parts) > 0 {
		text := strings.TrimSpace(gr.Candidates[0].Content.Parts[0].Text)
		if text != "" {
			return text, nil
		}
	}
	if s := parseTextFromGenericResponse(body); s != "" {
		return s, nil
	}
	return "", errEmptyResponse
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
					if parts, ok := content["parts"].([]interface{}); ok && len(parts) > 0 {
						if p0, ok := parts[0].(map[string]interface{}); ok {
							if txt, ok := p0["text"].(string); ok && strings.TrimSpace(txt) != "" {
								return strings.TrimSpace(txt)
							}
						}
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
	if s := strings.TrimSpace(string(b)); s != "" {
		return s
	}
	return ""
}

package gemini

import (
	"context"
	"regexp"
	"strings"
)

type SearchAdapter interface {
	ShouldSearch(userText string) bool
	BuildRequest(ctx context.Context, query string) (*SearchRequest, error)
}

type SearchRequest struct {
	Tools []Tool
}

type GoogleSearchAdapter struct{}

var geminiSearchIntentRe = regexp.MustCompile(
	`(?i)(?:^|[^а-яёa-z0-9])(поищи|загугли|погугли|гугли|(?:найди|проверь|посмотри|глянь)[\s,]+(?:[^.?!\n]{0,40}\s+)?в\s+(?:интернете|инете|инет|сети)|что\s+(?:пишут|говорят)\s+в\s+(?:интернете|инете|сети))(?:[^а-яёa-z0-9]|$)`,
)

func (GoogleSearchAdapter) ShouldSearch(userText string) bool {
	text := strings.TrimSpace(userText)
	if text == "" {
		return false
	}
	return geminiSearchIntentRe.MatchString(text)
}

func (GoogleSearchAdapter) BuildTools() []Tool {
	return []Tool{
		{GoogleSearch: &struct{}{}},
	}
}

func (a GoogleSearchAdapter) BuildRequest(_ context.Context, _ string) (*SearchRequest, error) {
	return &SearchRequest{Tools: a.BuildTools()}, nil
}

// skipsGoogleSearch returns true for models where the google_search tool
// should not be sent (gemini-3* causes MALFORMED_FUNCTION_CALL; gemini-4*
// grounding requires a paid tier and fails on the free tier).
func skipsGoogleSearch(model string) bool {
	return strings.HasPrefix(model, "gemini-3") || strings.HasPrefix(model, "gemini-4")
}

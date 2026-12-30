package gemini

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/reminder"
	"github.com/denis1011101/super_cm_bot/internal/storage"
	"github.com/denis1011101/super_cm_bot/internal/testutil"
	"github.com/go-telegram/bot/models"
)

func TestGeminiAgentDefaultAttemptTimeoutIs10sAndFallsBack(t *testing.T) {
	defaultAgent := NewAgentWithConfig(Config{APIKey: "test-key"})
	if defaultAgent.attemptTimeout != 10*time.Second {
		t.Fatalf("default attemptTimeout = %v, want 10s", defaultAgent.attemptTimeout)
	}
	if defaultAgent.client.Timeout != 10*time.Second {
		t.Fatalf("default client.Timeout = %v, want 10s", defaultAgent.client.Timeout)
	}

	synctest.Test(t, func(t *testing.T) {
		var modelsTried []string
		// Transport with no http.Client.Timeout: per-attempt context timeout must enforce 10s.
		client := &http.Client{
			Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
				model := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1beta/models/"), ":generateContent")
				modelsTried = append(modelsTried, model)
				if model == "gemini-4-hydrogen" {
					<-r.Context().Done()
					return nil, r.Context().Err()
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"ответ от резервной"}]}}]}`)),
				}, nil
			}),
		}

		agent := NewAgentWithConfig(Config{
			Client:         client,
			APIKey:         "test-key",
			Model:          "gemini-4-hydrogen",
			FallbackModels: []string{"gemini-3.8-flash"},
		})

		start := time.Now()
		reply, err := agent.callLLM(context.Background(), "sys", "user", "user", false)
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("callLLM error: %v", err)
		}
		if reply != "ответ от резервной" {
			t.Fatalf("reply = %q, want %q", reply, "ответ от резервной")
		}
		if elapsed != 10*time.Second {
			t.Fatalf("elapsed = %v, want 10s", elapsed)
		}
		wantModels := []string{"gemini-4-hydrogen", "gemini-3.8-flash"}
		if !slices.Equal(modelsTried, wantModels) {
			t.Fatalf("modelsTried = %v, want %v", modelsTried, wantModels)
		}
	})
}

func TestGeminiAgentTimeoutThen503MovesToThirdModel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var modelsTried []string
		client := &http.Client{
			Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
				model := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1beta/models/"), ":generateContent")
				modelsTried = append(modelsTried, model)
				switch model {
				case "gemini-4-hydrogen":
					<-r.Context().Done()
					return nil, r.Context().Err()
				case "gemini-3.8-flash":
					return &http.Response{
						StatusCode: http.StatusServiceUnavailable,
						Body:       io.NopCloser(strings.NewReader(`{"error":{"code":503,"status":"UNAVAILABLE"}}`)),
					}, nil
				default:
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"успех с третьей"}]}}]}`)),
					}, nil
				}
			}),
		}

		agent := NewAgentWithConfig(Config{
			Client:         client,
			APIKey:         "test-key",
			Model:          "gemini-4-hydrogen",
			FallbackModels: []string{"gemini-3.8-flash", "gemini-3.6-flash"},
			MaxAttempts:    2,
			RetryDelay:     func(int) time.Duration { return time.Second },
		})

		start := time.Now()
		reply, err := agent.callLLM(context.Background(), "sys", "user", "user", false)
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("callLLM error: %v", err)
		}
		if reply != "успех с третьей" {
			t.Fatalf("reply = %q, want %q", reply, "успех с третьей")
		}
		if elapsed != 11*time.Second {
			t.Fatalf("elapsed = %v, want 11s (10s timeout + 1s retry backoff)", elapsed)
		}
		wantModels := []string{"gemini-4-hydrogen", "gemini-3.8-flash", "gemini-3.8-flash", "gemini-3.6-flash"}
		if !slices.Equal(modelsTried, wantModels) {
			t.Fatalf("modelsTried = %v, want %v", modelsTried, wantModels)
		}
	})
}

func TestParseGeminiResponse_MultiPartPreservesSpacesAndSkipsThought(t *testing.T) {
	cases := []struct {
		name         string
		body         string
		wantText     string
		wantTotal    int
		wantVisible  int
		wantThought  int
		wantFinish   string
		wantTotalTok int
	}{
		{
			name: "skips_thought_and_preserves_spaces",
			body: `{
				"candidates": [{
					"finishReason": "STOP",
					"content": {
						"parts": [
							{"text": "hidden reasoning", "thought": true},
							{"text": "Привет, "},
							{"text": "как дела? "},
							{"text": "Всё ок!"}
						]
					}
				}],
				"usageMetadata": {
					"promptTokenCount": 50,
					"candidatesTokenCount": 12,
					"thoughtsTokenCount": 20,
					"totalTokenCount": 82
				}
			}`,
			wantText:     "Привет, как дела? Всё ок!",
			wantTotal:    4,
			wantVisible:  3,
			wantThought:  1,
			wantFinish:   "STOP",
			wantTotalTok: 82,
		},
		{
			name: "joins_split_word_without_extra_space",
			body: `{
				"candidates": [{
					"finishReason": "STOP",
					"content": {
						"parts": [
							{"text": "То"},
							{"text": "чно, за ночь +100 не накрутить 😄"}
						]
					}
				}]
			}`,
			wantText:    "Точно, за ночь +100 не накрутить 😄",
			wantTotal:   2,
			wantVisible: 2,
			wantThought: 0,
			wantFinish:  "STOP",
		},
		{
			name: "thought_only_returns_empty",
			body: `{
				"candidates": [{
					"finishReason": "STOP",
					"content": {
						"parts": [
							{"text": "only internal thought", "thought": true}
						]
					}
				}]
			}`,
			wantText:    "",
			wantTotal:   1,
			wantVisible: 0,
			wantThought: 1,
			wantFinish:  "STOP",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseGeminiResponse([]byte(tc.body))
			if got.Text != tc.wantText {
				t.Fatalf("Text = %q, want %q", got.Text, tc.wantText)
			}
			if got.TotalParts != tc.wantTotal || got.VisibleParts != tc.wantVisible || got.ThoughtParts != tc.wantThought {
				t.Fatalf("parts = (total=%d visible=%d thought=%d), want (%d,%d,%d)",
					got.TotalParts, got.VisibleParts, got.ThoughtParts,
					tc.wantTotal, tc.wantVisible, tc.wantThought)
			}
			if got.FinishReason != tc.wantFinish {
				t.Fatalf("FinishReason = %q, want %q", got.FinishReason, tc.wantFinish)
			}
			if got.Usage.TotalTokenCount != tc.wantTotalTok {
				t.Fatalf("TotalTokenCount = %d, want %d", got.Usage.TotalTokenCount, tc.wantTotalTok)
			}
		})
	}

	generic := parseTextFromGenericResponse([]byte(`{"candidates":[{"content":{"parts":[{"text":"secret","thought":true},{"text":"Раз "},{"text":"два"}]}}]}`))
	if generic != "Раз два" {
		t.Fatalf("parseTextFromGenericResponse = %q, want %q", generic, "Раз два")
	}
	thoughtOnlyGeneric := parseTextFromGenericResponse([]byte(`{"candidates":[{"content":{"parts":[{"text":"secret","thought":true}]}}]}`))
	if thoughtOnlyGeneric != "" {
		t.Fatalf("thought-only generic response must be empty, got %q", thoughtOnlyGeneric)
	}
}

func TestGeminiAgentThoughtOnlyResponseFallsBackWithoutLeakingThought(t *testing.T) {
	var modelsTried []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		model := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1beta/models/"), ":generateContent")
		modelsTried = append(modelsTried, model)
		w.Header().Set("Content-Type", "application/json")
		if model == "gemini-4-hydrogen" {
			_, _ = w.Write([]byte(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"internal thought must not leak","thought":true}]}}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"Видимый ответ"}]}}]}`))
	}))
	defer server.Close()

	agent := NewAgentWithConfig(Config{
		Client:         server.Client(),
		APIKey:         "test-key",
		APIBaseURL:     server.URL,
		Model:          "gemini-4-hydrogen",
		FallbackModels: []string{"gemini-3.8-flash"},
	})

	reply, err := agent.callLLM(context.Background(), "sys", "usr", "usr", false)
	if err != nil {
		t.Fatalf("callLLM error: %v", err)
	}
	if reply != "Видимый ответ" {
		t.Fatalf("reply = %q, want %q", reply, "Видимый ответ")
	}
	if !slices.Equal(modelsTried, []string{"gemini-4-hydrogen", "gemini-3.8-flash"}) {
		t.Fatalf("modelsTried = %v", modelsTried)
	}
}

func TestDetectTruncation_PreservesValidShortRepliesAndCatchesObviousCutoffs(t *testing.T) {
	validCases := []struct {
		text         string
		finishReason string
	}{
		{"Да", "STOP"},
		{"да", "STOP"},
		{"Да!", "STOP"},
		{"Да.", "STOP"},
		{"Да?", "STOP"},
		{"Да 😄", "STOP"},
		{"Ты", "STOP"},
		{"Я", "STOP"},
		{"Мы", "STOP"},
		{"Он", "STOP"},
		{"ИИ", "STOP"},
		{"Нет", "STOP"},
		{"Ок", "STOP"},
		{"ok", ""},
		{"Ага", "STOP"},
		{"Угу", "STOP"},
		{"Лол", "STOP"},
		{"Го", "STOP"},
		{"Хз", "STOP"},
		{"42", "STOP"},
		{"+5", "STOP"},
		{"🔥", "STOP"},
		{"Привет)", "STOP"},
		{"Ну и что", "STOP"},
		{"[REMIND: 2026-12-20 20:00 | калик]", "STOP"},
		{"Да [SAVE: Денис — любит Go]", "STOP"},
		{"Погнали 😉 [CMD: /giga]", "STOP"},
		{"За ночь +100 в /pen реально только если поймать SWAP 😄", "STOP"},
	}

	for _, tc := range validCases {
		if reason := detectTruncation(tc.text, tc.finishReason); reason != "" {
			t.Errorf("detectTruncation(%q, %q) = %q, want empty (valid reply)", tc.text, tc.finishReason, reason)
		}
	}

	truncatedCases := []struct {
		text         string
		finishReason string
		wantPrefix   string
	}{
		{"То", "STOP", "short_fragment"},
		{"У", "", "short_fragment"},
		{"Пр", "STOP", "short_fragment"},
		{"Да", "MAX_TOKENS", "finish_reason:MAX_TOKENS"},
		{"Полный ответ но оборван", "MAX_TOKENS", "finish_reason:MAX_TOKENS"},
		{"Записал [REMIND: 2026-12-20 20:00", "STOP", "unclosed_tag"},
		{"Красавчик! [SAVE: Денис — тест", "STOP", "unclosed_tag"},
		{"Вот правила /pen:", "STOP", "dangling_punctuation"},
		{"Ну смотри,", "STOP", "dangling_punctuation"},
		{"За ночь —", "STOP", "dangling_punctuation"},
		{"В «правилах", "STOP", "unclosed_quote"},
		{"Это зависит от", "STOP", "dangling_word"},
		{"Не выйдет, потому что", "STOP", "dangling_word"},
	}

	for _, tc := range truncatedCases {
		got := detectTruncation(tc.text, tc.finishReason)
		if !strings.HasPrefix(got, tc.wantPrefix) {
			t.Errorf("detectTruncation(%q, %q) = %q, want prefix %q", tc.text, tc.finishReason, got, tc.wantPrefix)
		}
	}
}

func TestGeminiAgentRetriesTruncatedResponseAndRecovers(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if calls.Add(1) == 1 {
			_, _ = w.Write([]byte(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"То"}]}}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"Точно нет, в /pen максимум +5 см раз в 4ч 😄"}]}}]}`))
	}))
	defer server.Close()

	agent := NewAgentWithConfig(Config{
		Client:         server.Client(),
		APIKey:         "test-key",
		APIBaseURL:     server.URL,
		Model:          "gemini-4-hydrogen",
		FallbackModels: []string{"gemini-3.8-flash"},
		MaxAttempts:    1, // truncation retry must still work once
	})

	reply, err := agent.callLLM(context.Background(), "sys", "usr", "usr", false)
	if err != nil {
		t.Fatalf("callLLM error: %v", err)
	}
	if reply != "Точно нет, в /pen максимум +5 см раз в 4ч 😄" {
		t.Fatalf("reply = %q", reply)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2", calls.Load())
	}
}

func TestGeminiAgentTruncationRetryIsBoundedAndFallsBack(t *testing.T) {
	t.Run("falls_back_to_valid_short_da", func(t *testing.T) {
		var (
			mu          sync.Mutex
			modelsTried []string
		)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			model := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1beta/models/"), ":generateContent")
			mu.Lock()
			modelsTried = append(modelsTried, model)
			mu.Unlock()

			w.Header().Set("Content-Type", "application/json")
			if model == "gemini-4-hydrogen" {
				_, _ = w.Write([]byte(`{"candidates":[{"finishReason":"MAX_TOKENS","content":{"parts":[{"text":"То"}]}}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"Да"}]}}]}`))
		}))
		defer server.Close()

		agent := NewAgentWithConfig(Config{
			Client:         server.Client(),
			APIKey:         "test-key",
			APIBaseURL:     server.URL,
			Model:          "gemini-4-hydrogen",
			FallbackModels: []string{"gemini-3.8-flash"},
		})

		reply, err := agent.callLLM(context.Background(), "sys", "usr", "usr", false)
		if err != nil {
			t.Fatalf("callLLM error: %v", err)
		}
		if reply != "Да" {
			t.Fatalf("reply = %q, want %q", reply, "Да")
		}

		want := []string{"gemini-4-hydrogen", "gemini-4-hydrogen", "gemini-3.8-flash"}
		if !slices.Equal(modelsTried, want) {
			t.Fatalf("modelsTried = %v, want %v", modelsTried, want)
		}
	})

	t.Run("all_truncated_stops_with_bounded_retries_and_returns_error", func(t *testing.T) {
		var (
			mu          sync.Mutex
			modelsTried []string
		)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			model := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1beta/models/"), ":generateContent")
			mu.Lock()
			modelsTried = append(modelsTried, model)
			mu.Unlock()

			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"То"}]}}]}`))
		}))
		defer server.Close()

		agent := NewAgentWithConfig(Config{
			Client:         server.Client(),
			APIKey:         "test-key",
			APIBaseURL:     server.URL,
			Model:          "gemini-4-hydrogen",
			FallbackModels: []string{"gemini-3.8-flash", "gemini-3.6-flash", "gemini-3.5-flash-lite"},
		})

		reply, err := agent.callLLM(context.Background(), "sys", "usr", "usr", false)
		if !errors.Is(err, errTruncatedResponse) {
			t.Fatalf("err = %v, want errTruncatedResponse (reply=%q)", err, reply)
		}
		if reply != "" {
			t.Fatalf("truncated reply must not be returned, got %q", reply)
		}
		// 1 retry on primary + 1 retry on first fallback = 2 global truncation retries max; remaining models get 1 try each.
		want := []string{
			"gemini-4-hydrogen", "gemini-4-hydrogen",
			"gemini-3.8-flash", "gemini-3.8-flash",
			"gemini-3.6-flash",
			"gemini-3.5-flash-lite",
		}
		if !slices.Equal(modelsTried, want) {
			t.Fatalf("modelsTried = %v, want %v", modelsTried, want)
		}
	})
}

func TestGeminiAgentLogsDiagnosticsWithoutSecretsOrText(t *testing.T) {
	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	const (
		secretKey     = "SUPER-SECRET-GEMINI-KEY-98765"
		secretPrompt  = "SECRET_USER_PROMPT_PAYLOAD"
		secretSys     = "SECRET_SYSTEM_INSTRUCTIONS"
		secretThought = "SECRET_INTERNAL_THOUGHT_CHAIN"
		secretReply   = "SECRET_VISIBLE_REPLY_TEXT"
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"candidates": [{
				"finishReason": "STOP",
				"content": {
					"parts": [
						{"text": "` + secretThought + `", "thought": true},
						{"text": "SECRET_VISIBLE_"},
						{"text": "REPLY_TEXT"}
					]
				}
			}],
			"usageMetadata": {
				"promptTokenCount": 111,
				"candidatesTokenCount": 22,
				"thoughtsTokenCount": 33,
				"totalTokenCount": 166
			}
		}`))
	}))
	defer server.Close()

	agent := NewAgentWithConfig(Config{
		Client:     server.Client(),
		APIKey:     secretKey,
		APIBaseURL: server.URL,
		Model:      "gemini-4-hydrogen",
	})

	reply, err := agent.callLLM(context.Background(), secretSys, secretPrompt, secretPrompt, false)
	if err != nil {
		t.Fatalf("callLLM error: %v", err)
	}
	if reply != secretReply {
		t.Fatalf("reply = %q, want %q", reply, secretReply)
	}

	logged := logBuf.String()
	for _, want := range []string{
		"model=gemini-4-hydrogen",
		"status=200",
		"duration=",
		"finish_reason=STOP",
		"parts=3",
		"visible_parts=2",
		"thought_parts=1",
		"prompt_tokens=111",
		"candidates_tokens=22",
		"thought_tokens=33",
		"total_tokens=166",
		"outcome=ok",
	} {
		if !strings.Contains(logged, want) {
			t.Errorf("log missing %q:\n%s", want, logged)
		}
	}

	for _, forbidden := range []string{secretKey, secretPrompt, secretSys, secretThought, secretReply} {
		if strings.Contains(logged, forbidden) {
			t.Errorf("log leaked forbidden content %q:\n%s", forbidden, logged)
		}
	}
}

func TestGetPersonas_LengthPenRulesQuoteAndTagsPreserved(t *testing.T) {
	normalDay := time.Date(2026, time.May, 10, 12, 0, 0, 0, time.UTC)
	sys, _ := getPersonas("Привет", normalDay)

	for _, want := range []string{
		"MAX 50 characters",
		"MAX 150 characters",
		"Рифма",
		"The latest message is a reply to:",
		"4h",
		"-5..+5",
		"RESET",
		"SWAP",
		"random active chat member",
		"/giga",
		"+1..+15",
		"/unh",
		"x1..x5",
		"[SAVE: Name — fact]",
		"[CMD: /giga]",
		"[CMD: /unh]",
	} {
		if !strings.Contains(sys, want) {
			t.Errorf("system prompt missing %q:\n%s", want, sys)
		}
	}

	remSys := reminder.SystemPrompt(normalDay)
	if !strings.Contains(remSys, "applicable length limit") {
		t.Errorf("reminder.SystemPrompt missing neutral length limit phrasing:\n%s", remSys)
	}
	if strings.Contains(remSys, "50-character") {
		t.Errorf("reminder.SystemPrompt still hardcodes 50-character limit:\n%s", remSys)
	}

	// Holiday additions must not re-impose a hard 50-char cap over substantive replies.
	for _, holidayDate := range []time.Time{
		time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC),
		time.Date(2027, time.January, 13, 12, 0, 0, 0, time.UTC),
		time.Date(2026, time.February, 17, 12, 0, 0, 0, time.UTC),
	} {
		for range 20 {
			hSys, _ := getPersonas("вопрос", holidayDate)
			if strings.Contains(hSys, "within one sentence and 50 characters") {
				t.Fatalf("holiday prompt on %s re-imposed 50-char override:\n%s", holidayDate.Format("2006-01-02"), hSys)
			}
		}
	}
}

func TestGeminiAgentMultiPartResponsePreservesTagsAndCommands(t *testing.T) {
	db := setupGeminiDB(t)
	now := time.Date(2026, time.December, 29, 23, 0, 0, 0, time.UTC)
	const chatID = int64(-100999)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"candidates": [{
				"finishReason": "STOP",
				"content": {
					"parts": [
						{"text": "thinking about rhyme...", "thought": true},
						{"text": "Ночь — и сразу прочь! 😄 "},
						{"text": "[SAVE: Денис — любит рифмы] [CMD: /giga]"}
					]
				}
			}]
		}`))
	}))
	defer server.Close()

	var cmdTriggered atomic.Value
	agent := NewAgentWithConfig(Config{
		DB:         db,
		Client:     server.Client(),
		APIKey:     "test-key",
		APIBaseURL: server.URL,
		Model:      "gemini-4-hydrogen",
		Now:        func() time.Time { return now },
		AutoCommandHandler: func(_ models.Message, cmd string) bool {
			cmdTriggered.Store(cmd)
			return true
		},
	})
	agent.autoCmdRoll = func() bool { return true }

	msg := models.Message{
		ID:   50,
		Date: int(now.Unix()),
		Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
		From: &models.User{ID: 42, FirstName: "Денис"},
		Text: "Рифма",
		ReplyToMessage: &models.Message{
			ID:   49,
			Chat: models.Chat{ID: chatID, Type: models.ChatTypeGroup},
			From: &models.User{ID: 11, FirstName: "Дима"},
			Text: "Ну и ночь",
		},
	}

	if err := agent.respond(msg, true); err != nil {
		t.Fatalf("respond error: %v", err)
	}

	if reply := waitForGeminiReply(t, db, chatID); reply != "Ночь — и сразу прочь! 😄" {
		t.Fatalf("saved reply = %q, want %q", reply, "Ночь — и сразу прочь! 😄")
	}
	facts, err := storage.LoadRandomGeminiUserFacts(db, chatID, 10)
	if err != nil || len(facts) != 1 || facts[0].UserName != "Денис" || facts[0].Fact != "любит рифмы" {
		t.Fatalf("saved facts = %+v (err=%v)", facts, err)
	}
	if gotCmd, _ := cmdTriggered.Load().(string); gotCmd != "/giga" {
		t.Fatalf("auto command = %q, want /giga", gotCmd)
	}
}

func TestGeminiAgentBlockedResponsesStopWithoutRetryOrFallback(t *testing.T) {
	cases := []struct {
		name      string
		body      string
		useSearch bool
	}{
		{
			name: "prompt_feedback_safety_without_candidates",
			body: `{"promptFeedback":{"blockReason":"SAFETY"},"usageMetadata":{"promptTokenCount":12,"totalTokenCount":12}}`,
		},
		{
			name: "finish_reason_safety_with_text",
			body: `{"candidates":[{"finishReason":"SAFETY","content":{"parts":[{"text":"partial unsafe text"}]}}]}`,
		},
		{
			name: "finish_reason_safety_empty_text",
			body: `{"candidates":[{"finishReason":"SAFETY","content":{"parts":[]}}]}`,
		},
		{
			name:      "search_prompt_feedback_safety_does_not_fallback",
			body:      `{"promptFeedback":{"blockReason":"SAFETY"},"usageMetadata":{"promptTokenCount":15,"totalTokenCount":15}}`,
			useSearch: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			agent := NewAgentWithConfig(Config{
				Client:         server.Client(),
				APIKeys:        []string{"key-1", "key-2"},
				APIBaseURL:     server.URL,
				Model:          "gemini-4-hydrogen",
				SearchModel:    "gemini-2.5-flash-lite",
				FallbackModels: []string{"gemini-3.8-flash"},
			})

			reply, err := agent.callLLM(context.Background(), "sys", "usr", "поищи тест", tc.useSearch)
			if !errors.Is(err, errBlockedResponse) {
				t.Fatalf("err = %v, want errBlockedResponse (reply=%q)", err, reply)
			}
			if reply != "" {
				t.Fatalf("blocked response must return empty reply, got %q", reply)
			}
			if calls.Load() != 1 {
				t.Fatalf("blocked response must not retry or switch model/key, got %d calls", calls.Load())
			}
		})
	}

	t.Run("service_json_without_candidates_falls_back_not_raw_json", func(t *testing.T) {
		var modelsTried []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			model := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1beta/models/"), ":generateContent")
			modelsTried = append(modelsTried, model)
			w.Header().Set("Content-Type", "application/json")
			if model == "gemini-4-hydrogen" {
				_, _ = w.Write([]byte(`{"usageMetadata":{"promptTokenCount":10,"totalTokenCount":10},"modelVersion":"gemini-4-hydrogen"}`))
				return
			}
			_, _ = w.Write([]byte(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"нормальный ответ"}]}}]}`))
		}))
		defer server.Close()

		agent := NewAgentWithConfig(Config{
			Client:         server.Client(),
			APIKey:         "test-key",
			APIBaseURL:     server.URL,
			Model:          "gemini-4-hydrogen",
			FallbackModels: []string{"gemini-3.8-flash"},
		})

		reply, err := agent.callLLM(context.Background(), "sys", "usr", "usr", false)
		if err != nil {
			t.Fatalf("callLLM error: %v", err)
		}
		if reply != "нормальный ответ" {
			t.Fatalf("reply = %q, want %q", reply, "нормальный ответ")
		}
		if !slices.Equal(modelsTried, []string{"gemini-4-hydrogen", "gemini-3.8-flash"}) {
			t.Fatalf("modelsTried = %v", modelsTried)
		}
	})
}

func TestGeminiAgentValidShortPronounsDoNotRetry(t *testing.T) {
	for _, word := range []string{"Ты", "Я", "Мы", "Он", "ИИ", "Да"} {
		t.Run(word, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"` + word + `"}]}}]}`))
			}))
			defer server.Close()

			agent := NewAgentWithConfig(Config{
				Client:         server.Client(),
				APIKey:         "test-key",
				APIBaseURL:     server.URL,
				Model:          "gemini-4-hydrogen",
				FallbackModels: []string{},
			})

			reply, err := agent.callLLM(context.Background(), "sys", "usr", "usr", false)
			if err != nil {
				t.Fatalf("callLLM(%q) error: %v", word, err)
			}
			if reply != word {
				t.Fatalf("reply = %q, want %q", reply, word)
			}
			if calls.Load() != 1 {
				t.Fatalf("valid short reply %q triggered %d calls, want 1", word, calls.Load())
			}
		})
	}
}

func TestGeminiAgentPerModelTruncationBudgetAcrossKeysAndSearch(t *testing.T) {
	t.Run("across_key_rotation_on_same_model", func(t *testing.T) {
		var routes []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := r.Header.Get("x-goog-api-key")
			routes = append(routes, key)
			if len(routes) == 2 {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(geminiDailyQuotaResponse))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"То"}]}}]}`))
		}))
		defer server.Close()

		agent := NewAgentWithConfig(Config{
			Client:         server.Client(),
			APIKeys:        []string{"key-1", "key-2"},
			APIBaseURL:     server.URL,
			Model:          "gemini-4-hydrogen",
			FallbackModels: []string{},
		})

		_, err := agent.callLLM(context.Background(), "sys", "usr", "usr", false)
		if !errors.Is(err, errTruncatedResponse) {
			t.Fatalf("err = %v, want errTruncatedResponse", err)
		}
		// key-1 "То" (retry 1/1) -> key-1 daily 429 -> key-2 "То" (model budget spent, stop) = 3 calls total.
		want := []string{"key-1", "key-1", "key-2"}
		if !slices.Equal(routes, want) {
			t.Fatalf("routes = %v, want %v", routes, want)
		}
	})

	t.Run("when_search_model_equals_primary_model", func(t *testing.T) {
		var calls []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			model := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1beta/models/"), ":generateContent")
			body, _ := io.ReadAll(r.Body)
			mode := "plain"
			if strings.Contains(string(body), "google_search") {
				mode = "search"
			}
			calls = append(calls, model+"/"+mode)
			w.Header().Set("Content-Type", "application/json")
			if model == "gemini-3.8-flash" {
				_, _ = w.Write([]byte(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"ответ фолбека"}]}}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"То"}]}}]}`))
		}))
		defer server.Close()

		agent := NewAgentWithConfig(Config{
			Client:         server.Client(),
			APIKey:         "test-key",
			APIBaseURL:     server.URL,
			Model:          "gemini-2.5-flash-lite",
			SearchModel:    "gemini-2.5-flash-lite",
			FallbackModels: []string{"gemini-3.8-flash"},
		})

		reply, err := agent.callLLM(context.Background(), "sys", "usr", "поищи", true)
		if err != nil {
			t.Fatalf("callLLM error: %v", err)
		}
		if reply != "ответ фолбека" {
			t.Fatalf("reply = %q, want %q", reply, "ответ фолбека")
		}
		// search tries 2.5-flash-lite twice (1 retry), then plain tries 2.5-flash-lite once (model budget spent), then 3.8-flash.
		want := []string{
			"gemini-2.5-flash-lite/search",
			"gemini-2.5-flash-lite/search",
			"gemini-2.5-flash-lite/plain",
			"gemini-3.8-flash/plain",
		}
		if !slices.Equal(calls, want) {
			t.Fatalf("calls = %v, want %v", calls, want)
		}
	})
}

func TestGeminiAgent503ErrorBodyNotLeakedInLogs(t *testing.T) {
	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	const secretMarker = "SECRET_503_BODY_MARKER_XYZ"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"code":503,"message":"upstream failed ` + secretMarker + `"}}`))
	}))
	defer server.Close()

	agent := NewAgentWithConfig(Config{
		Client:         server.Client(),
		APIKey:         "test-key",
		APIBaseURL:     server.URL,
		Model:          "gemini-4-hydrogen",
		FallbackModels: []string{},
		MaxAttempts:    2,
		RetryDelay:     func(int) time.Duration { return 0 },
	})

	_, err := agent.callLLM(context.Background(), "sys", "usr", "usr", false)
	if err == nil {
		t.Fatal("expected 503 error")
	}
	if strings.Contains(err.Error(), secretMarker) {
		t.Fatalf("error string leaked response body: %q", err.Error())
	}
	if strings.Contains(logBuf.String(), secretMarker) {
		t.Fatalf("logs leaked 503 response body:\n%s", logBuf.String())
	}
}

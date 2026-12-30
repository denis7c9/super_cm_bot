package testutil

import (
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	telegram "github.com/go-telegram/bot"
)

// RoundTripFunc adapts a function to http.RoundTripper for mock HTTP clients.
type RoundTripFunc func(*http.Request) (*http.Response, error)

func (f RoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

// NewMockTelegramBot creates a Telegram bot pointed at a mock HTTP client.
func NewMockTelegramBot(t *testing.T, client *http.Client, options ...telegram.Option) *telegram.Bot {
	t.Helper()
	options = append(options, telegram.WithServerURL("https://telegram.test"), telegram.WithHTTPClient(time.Minute, client))
	bot, err := telegram.New("123456:fake-token", options...)
	if err != nil {
		t.Fatalf("create mock Telegram bot: %v", err)
	}
	return bot
}

// MockSendBot returns a mock bot whose sendMessage succeeds when sendOK is true.
func MockSendBot(t *testing.T, sendOK bool) *telegram.Bot {
	t.Helper()
	client := &http.Client{
		Transport: RoundTripFunc(func(r *http.Request) (*http.Response, error) {
			body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot","username":"test_bot"}}`
			status := http.StatusOK
			if strings.Contains(r.URL.Path, "/sendMessage") {
				body = `{"ok":true,"result":{"message_id":1,"date":0,"chat":{"id":-987654321,"type":"group"},"text":"ok"}}`
				if !sendOK {
					status = http.StatusBadRequest
					body = `{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`
				}
			}
			return &http.Response{
				StatusCode: status,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(body)),
				Request:    r,
			}, nil
		}),
	}
	return NewMockTelegramBot(t, client)
}

// SetupTestEnvironment создает временную директорию для теста и меняет текущий рабочий каталог на эту директорию.
// Если returnTempDir равно true, возвращает путь к временной директории и функцию для восстановления оригинального рабочего каталога.
// Если returnTempDir равно false, возвращает только функцию для восстановления оригинального рабочего каталога.
func SetupTestEnvironment(t *testing.T, returnTempDir bool) (string, func()) {
	t.Helper()
	tempDir := t.TempDir()

	originalDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("Failed to get current working directory: %v", err)
	}

	if err := os.Chdir(tempDir); err != nil {
		t.Fatalf("Failed to change working directory: %v", err)
	}

	restoreFunc := func() {
		if err := os.Chdir(originalDir); err != nil {
			t.Fatalf("Failed to restore original working directory: %v", err)
		}
	}

	if returnTempDir {
		return tempDir, restoreFunc
	}
	return "", restoreFunc
}

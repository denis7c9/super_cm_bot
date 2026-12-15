package tg_test

import (
	"database/sql"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/storage"
	"github.com/denis1011101/super_cm_bot/internal/testutil"
	"github.com/denis1011101/super_cm_bot/internal/tg"
	_ "github.com/mattn/go-sqlite3"
)

func setupBotDB(t *testing.T) *sql.DB {
	t.Helper()
	_, teardown := testutil.SetupTestEnvironment(t, false)
	t.Cleanup(teardown)

	db, err := storage.InitDB()
	if err != nil {
		t.Fatalf("Failed to initialize database: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Fatalf("Error closing database: %v", err)
		}
	})
	return db
}

// TestSendMessageRecordsOutgoingMemory — ответ команды уходит в память Gemini,
// иначе бот не понимает реплаи на собственные сообщения.
func TestSendMessageRecordsOutgoingMemory(t *testing.T) {
	db := setupBotDB(t)
	chatID := int64(-987654321)

	messenger := tg.NewMessenger(testutil.MockSendBot(t, true), db)
	messenger.SendMessage(chatID, "Вот 3 случайных факта из 12", 0)

	memCtx, err := storage.LoadGeminiMemoryContext(db, chatID, 10, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatalf("LoadGeminiMemoryContext: %v", err)
	}
	if memCtx != "bot: Вот 3 случайных факта из 12" {
		t.Fatalf("Expected outgoing message in memory, got %q", memCtx)
	}
}

// TestSendMessageWithoutOutgoingMemory — без включённой записи ничего не пишем.
func TestSendMessageWithoutOutgoingMemory(t *testing.T) {
	db := setupBotDB(t)
	chatID := int64(-987654321)

	messenger := tg.NewMessenger(testutil.MockSendBot(t, true), nil)
	messenger.SendMessage(chatID, "тишина", 0)

	memCtx, err := storage.LoadGeminiMemoryContext(db, chatID, 10, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatalf("LoadGeminiMemoryContext: %v", err)
	}
	if memCtx != "" {
		t.Fatalf("Expected empty memory, got %q", memCtx)
	}
}

// TestSendMessageDoesNotRecordFailedSend — недоставленное сообщение не должно
// оседать в памяти: бот бы помнил то, чего чат не видел.
func TestSendMessageDoesNotRecordFailedSend(t *testing.T) {
	db := setupBotDB(t)
	chatID := int64(-987654321)

	messenger := tg.NewMessenger(testutil.MockSendBot(t, false), db)
	messenger.SendMessage(chatID, "это не дойдёт", 0)

	memCtx, err := storage.LoadGeminiMemoryContext(db, chatID, 10, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatalf("LoadGeminiMemoryContext: %v", err)
	}
	if memCtx != "" {
		t.Fatalf("Expected empty memory after a failed send, got %q", memCtx)
	}
}

// TestSendMessageWithoutMemoryDoesNotRecord — вывод /myfacts идёт мимо памяти,
// иначе /forgetme стирает факты, а их копия остаётся в контексте.
func TestSendMessageWithoutMemoryDoesNotRecord(t *testing.T) {
	db := setupBotDB(t)
	chatID := int64(-987654321)

	messenger := tg.NewMessenger(testutil.MockSendBot(t, true), db)
	messenger.SendMessageWithoutMemory(chatID, "Вот 3 случайных факта из 12", 0)

	memCtx, err := storage.LoadGeminiMemoryContext(db, chatID, 10, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatalf("LoadGeminiMemoryContext: %v", err)
	}
	if memCtx != "" {
		t.Fatalf("Expected empty memory, got %q", memCtx)
	}
}

// TestRefreshUsernames_UpdatesWithSingleConnection — регрессия: UPDATE внутри RefreshUsernames
// не должен блокироваться на единственном соединении пула (MaxOpenConns=1).
func TestRefreshUsernames_UpdatesWithSingleConnection(t *testing.T) {
	db := setupBotDB(t)
	if _, err := db.Exec(
		`INSERT INTO pens (pen_name, tg_pen_id, tg_chat_id, pen_length, handsome_count, unhandsome_count) VALUES (?, ?, ?, 5, 0, 0)`,
		"user", 1, 100,
	); err != nil {
		t.Fatalf("insert pen: %v", err)
	}

	client := &http.Client{
		Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
			body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot","username":"test_bot"}}`
			if strings.Contains(r.URL.Path, "/getChatMember") {
				body = `{"ok":true,"result":{"status":"member","user":{"id":1,"is_bot":false,"first_name":"U","username":"new_name"}}}`
			}
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
		}),
	}
	bot := testutil.NewMockTelegramBot(t, client)

	done := make(chan error, 1)
	go func() { done <- tg.RefreshUsernames(db, bot) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RefreshUsernames: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("RefreshUsernames deadlocked")
	}

	var name string
	if err := db.QueryRow("SELECT pen_name FROM pens WHERE tg_pen_id = 1").Scan(&name); err != nil {
		t.Fatal(err)
	}
	if name != "new_name" {
		t.Fatalf("pen_name = %q, want new_name", name)
	}
}

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/game"
	"github.com/denis1011101/super_cm_bot/internal/router"
	"github.com/denis1011101/super_cm_bot/internal/storage"
	"github.com/denis1011101/super_cm_bot/internal/testutil"
	"github.com/denis1011101/super_cm_bot/internal/tg"
	"github.com/go-telegram/bot/models"
	_ "github.com/mattn/go-sqlite3"
)

func TestMain(m *testing.M) {
	if err := os.Setenv("BOT_TOKEN", "fake-token"); err != nil {
		log.Fatalf("Failed to set BOT_TOKEN: %v", err)
	}
	os.Exit(m.Run())
}

var replyPenSizeRe = regexp.MustCompile(`сайз: (-?\d+) см`)

func TestBotE2E(t *testing.T) {
	_, restoreFunc := testutil.SetupTestEnvironment(t, false)
	defer restoreFunc()

	db, err := storage.InitDB()
	if err != nil {
		t.Fatalf("Failed to initialize database: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Fatalf("Error closing database: %v", err)
		}
	}()

	var tableName string
	if err := db.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name='pens';").Scan(&tableName); err != nil || tableName != "pens" {
		t.Fatalf("Table 'pens' missing: name=%q err=%v", tableName, err)
	}

	const specificChatID = int64(-987654321)

	// Вставляем тестовые данные с давней датой, чтобы существующие пользователи
	// могли сразу выполнить команды.
	_, err = db.Exec(`
		INSERT INTO pens (pen_name, tg_pen_id, tg_chat_id, pen_length, pen_last_update_at, handsome_count, handsome_last_update_at, unhandsome_count, unhandsome_last_update_at)
		VALUES ('testuser1', 11111111, -987654321, 5, '2024-09-13 08:53:49+00:00', 10, '2024-09-18 21:04:00+00:00', 8, '2024-09-18 21:04:21+00:00'),
		       ('testuser2', 22222222, -987654321, 3, '2024-09-13 08:53:49+00:00', 5, '2024-09-18 21:04:00+00:00', 6, '2024-09-18 21:04:21+00:00'),
		       ('testuser3', 33333333, -987654321, 5, '2024-09-13 08:53:49+00:00', 0, NULL, 0, NULL)`)
	if err != nil {
		t.Fatalf("Failed to insert test data: %v", err)
	}

	type sentMessage struct {
		Text            string
		ReplyParameters string
	}

	sentCh := make(chan sentMessage, 32)
	client := &http.Client{
		Transport: testutil.RoundTripFunc(func(r *http.Request) (*http.Response, error) {
			body := `{"ok":true,"result":{"id":123456,"is_bot":true,"first_name":"TestBot","username":"test_bot"}}`
			if strings.HasSuffix(r.URL.Path, "/sendMessage") {
				if err := r.ParseMultipartForm(1 << 20); err != nil {
					return nil, err
				}
				sentCh <- sentMessage{
					Text:            r.Form.Get("text"),
					ReplyParameters: r.Form.Get("reply_parameters"),
				}
				body = `{"ok":true,"result":{"message_id":1,"date":0,"chat":{"id":-987654321,"type":"group"},"text":"ok"}}`
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(body)),
				Request:    r,
			}, nil
		}),
	}
	bot := testutil.NewMockTelegramBot(t, client)

	messenger := tg.NewMessenger(bot, db)
	gameSvc := game.NewService(db, messenger, 0)
	updateRouter := router.New(router.Config{
		DB:           db,
		Messenger:    messenger,
		ChatID:       specificChatID,
		SelfID:       123456,
		SelfUsername: "test_bot",
		Game:         gameSvc,
		Scheduler:    gameSvc.NewSelectionScheduler(specificChatID),
		EchoDelay:    func() time.Duration { return 0 },
	})

	dispatch := func(update models.Update) {
		u := update
		updateRouter.HandleUpdate(context.Background(), bot, &u)
	}
	dispatchText := func(msgID int, userID int64, text string) {
		dispatch(models.Update{
			ID: int64(msgID),
			Message: &models.Message{
				ID:   msgID,
				From: &models.User{ID: userID},
				Chat: models.Chat{ID: specificChatID, Type: models.ChatTypeGroup},
				Text: text,
				Date: int(time.Now().Unix()),
			},
		})
	}
	nextReply := func(t *testing.T) sentMessage {
		t.Helper()
		select {
		case msg := <-sentCh:
			return msg
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for Telegram reply")
			return sentMessage{}
		}
	}
	assertNoReply := func(t *testing.T) {
		t.Helper()
		select {
		case msg := <-sentCh:
			t.Fatalf("unexpected Telegram reply: %q", msg.Text)
		default:
		}
	}
	penLengthOf := func(t *testing.T, userID int64) int {
		t.Helper()
		pen, err := storage.GetUserPen(db, userID, specificChatID)
		if err != nil {
			t.Fatalf("GetUserPen(%d): %v", userID, err)
		}
		return pen.Size
	}
	parseReplyPenSize := func(t *testing.T, text string) int {
		t.Helper()
		match := replyPenSizeRe.FindStringSubmatch(text)
		if len(match) < 2 {
			t.Fatalf("expected pen size in reply %q", text)
		}
		n, err := strconv.Atoi(match[1])
		if err != nil {
			t.Fatalf("parse pen size %q: %v", match[1], err)
		}
		return n
	}
	sumColumn := func(t *testing.T, column string) int {
		t.Helper()
		var total int
		if err := db.QueryRow("SELECT COALESCE(SUM("+column+"), 0) FROM pens WHERE tg_chat_id = ?", specificChatID).Scan(&total); err != nil {
			t.Fatalf("sum %s: %v", column, err)
		}
		return total
	}

	var swappedTestUser2 bool

	t.Run("Registration", func(t *testing.T) {
		dispatchText(1, 44444444, "Hello")

		reply := nextReply(t)
		if !strings.Contains(reply.Text, "Велком") {
			t.Fatalf("expected welcome message, got %q", reply.Text)
		}
		if got := penLengthOf(t, 44444444); got != 5 {
			t.Fatalf("initial pen_length = %d, want 5", got)
		}
		var lastUpdate sql.NullTime
		if err := db.QueryRow("SELECT pen_last_update_at FROM pens WHERE tg_pen_id = ? AND tg_chat_id = ?", 44444444, specificChatID).Scan(&lastUpdate); err != nil {
			t.Fatalf("read initial update time: %v", err)
		}
		if lastUpdate.Valid {
			t.Fatal("new user should not have a spin timestamp before the first /pen")
		}
	})

	t.Run("FirstPenCommandAfterRegistration", func(t *testing.T) {
		dispatchText(2, 44444444, "/pen")

		reply := nextReply(t)
		if strings.Contains(reply.Text, "@testuser2") {
			swappedTestUser2 = true
		}
		wantSize := parseReplyPenSize(t, reply.Text)
		if got := penLengthOf(t, 44444444); got != wantSize {
			t.Fatalf("pen_length = %d, want %d (reply %q)", got, wantSize, reply.Text)
		}
	})

	t.Run("KlewoEchoWithoutReply", func(t *testing.T) {
		const testText = "@vasya клёво"
		dispatchText(3, 33333333, testText)

		reply := nextReply(t)
		if reply.Text != testText {
			t.Fatalf("echo text = %q, want %q", reply.Text, testText)
		}
		if reply.ReplyParameters != "" {
			t.Fatalf("expected echo without reply_parameters, got %q", reply.ReplyParameters)
		}
	})

	t.Run("PenCommandAndReply", func(t *testing.T) {
		dispatchText(4, 33333333, "/pen")

		reply := nextReply(t)
		if strings.Contains(reply.Text, "@testuser2") {
			swappedTestUser2 = true
		}
		wantSize := parseReplyPenSize(t, reply.Text)
		if got := penLengthOf(t, 33333333); got != wantSize {
			t.Fatalf("pen_length = %d, want %d (reply %q)", got, wantSize, reply.Text)
		}

		var replyParams models.ReplyParameters
		if err := json.Unmarshal([]byte(reply.ReplyParameters), &replyParams); err != nil || replyParams.MessageID != 4 {
			t.Fatalf("expected reply to message 4, got %q (err=%v)", reply.ReplyParameters, err)
		}

		expectedSecond := 3
		if swappedTestUser2 {
			expectedSecond = 5
		}
		if got := penLengthOf(t, 11111111); got != 5 {
			t.Fatalf("user 11111111 pen_length = %d, want 5", got)
		}
		if got := penLengthOf(t, 22222222); got != expectedSecond {
			t.Fatalf("user 22222222 pen_length = %d, want %d", got, expectedSecond)
		}
	})

	t.Run("PenCommandWithin4Hours", func(t *testing.T) {
		beforeSize := penLengthOf(t, 33333333)
		dispatchText(5, 33333333, "/pen")

		reply := nextReply(t)
		if !strings.Contains(reply.Text, "Приходи позже") {
			t.Fatalf("expected cooldown reply, got %q", reply.Text)
		}
		if got := penLengthOf(t, 33333333); got != beforeSize {
			t.Fatalf("pen_length changed during cooldown: got %d, want %d", got, beforeSize)
		}
	})

	t.Run("PenCommandAfter4Hours", func(t *testing.T) {
		past := time.Now().Add(-4 * time.Hour)
		if _, err := db.Exec("UPDATE pens SET pen_last_update_at = ? WHERE tg_pen_id = ? AND tg_chat_id = ?", past, 33333333, specificChatID); err != nil {
			t.Fatalf("rewind pen_last_update_at: %v", err)
		}

		dispatchText(6, 33333333, "/pen")

		reply := nextReply(t)
		wantSize := parseReplyPenSize(t, reply.Text)
		if got := penLengthOf(t, 33333333); got != wantSize {
			t.Fatalf("pen_length = %d, want %d (reply %q)", got, wantSize, reply.Text)
		}
	})

	t.Run("GigaCommand", func(t *testing.T) {
		beforeCount := sumColumn(t, "handsome_count")
		beforeUpdate, err := storage.GetGigaLastUpdateTime(db, specificChatID)
		if err != nil {
			t.Fatalf("GetGigaLastUpdateTime before: %v", err)
		}

		dispatchText(7, 33333333, "/giga")

		reply := nextReply(t)
		if strings.Contains(reply.Text, "Приходи позже") {
			t.Fatalf("unexpected cooldown reply for /giga: %q", reply.Text)
		}

		afterUpdate, err := storage.GetGigaLastUpdateTime(db, specificChatID)
		if err != nil {
			t.Fatalf("GetGigaLastUpdateTime after: %v", err)
		}
		if !afterUpdate.After(beforeUpdate) {
			t.Fatalf("handsome_last_update_at did not advance: before=%v after=%v", beforeUpdate, afterUpdate)
		}

		afterCount := sumColumn(t, "handsome_count")
		skipped := strings.Contains(reply.Text, "альфа! +10 000") || strings.Contains(reply.Text, "обойдёмся без гигачада")
		if !skipped && afterCount != beforeCount+1 {
			t.Fatalf("handsome_count sum = %d, want %d (reply %q)", afterCount, beforeCount+1, reply.Text)
		}
	})

	t.Run("UnhCommand", func(t *testing.T) {
		beforeCount := sumColumn(t, "unhandsome_count")
		beforeUpdate, err := storage.GetUnhandsomeLastUpdateTime(db, specificChatID)
		if err != nil {
			t.Fatalf("GetUnhandsomeLastUpdateTime before: %v", err)
		}

		dispatchText(8, 33333333, "/unh")

		reply := nextReply(t)
		if strings.Contains(reply.Text, "Приходи позже") {
			t.Fatalf("unexpected cooldown reply for /unh: %q", reply.Text)
		}

		afterUpdate, err := storage.GetUnhandsomeLastUpdateTime(db, specificChatID)
		if err != nil {
			t.Fatalf("GetUnhandsomeLastUpdateTime after: %v", err)
		}
		if !afterUpdate.After(beforeUpdate) {
			t.Fatalf("unhandsome_last_update_at did not advance: before=%v after=%v", beforeUpdate, afterUpdate)
		}

		afterCount := sumColumn(t, "unhandsome_count")
		skipped := strings.Contains(reply.Text, "сегодня все пидоры")
		if !skipped && afterCount != beforeCount+1 {
			t.Fatalf("unhandsome_count sum = %d, want %d (reply %q)", afterCount, beforeCount+1, reply.Text)
		}
	})

	t.Run("TopLenCommand", func(t *testing.T) {
		dispatchText(9, 33333333, "/toplen")
		reply := nextReply(t)
		if !strings.HasPrefix(reply.Text, "Топ 10 по длине пениса:\n") || !strings.Contains(reply.Text, "@testuser1") {
			t.Fatalf("unexpected /toplen reply: %q", reply.Text)
		}
	})

	t.Run("TopGigaCommand", func(t *testing.T) {
		dispatchText(10, 33333333, "/topgiga@test_bot")
		reply := nextReply(t)
		if !strings.HasPrefix(reply.Text, "Топ 10 гигачадов:\n") || !strings.Contains(reply.Text, "@testuser1") {
			t.Fatalf("unexpected /topgiga reply: %q", reply.Text)
		}
	})

	t.Run("TopUnhCommand", func(t *testing.T) {
		dispatchText(11, 33333333, "/topunh")
		reply := nextReply(t)
		if !strings.HasPrefix(reply.Text, "Топ 10 пидоров:\n") || !strings.Contains(reply.Text, "@testuser1") {
			t.Fatalf("unexpected /topunh reply: %q", reply.Text)
		}
	})

	t.Run("ForeignBotCommandIgnored", func(t *testing.T) {
		const userID = 77777777
		dispatchText(12, userID, "/toplen@unrelated_bot")
		assertNoReply(t)
		var player, member bool
		err := db.QueryRow(`
			SELECT EXISTS(SELECT 1 FROM pens WHERE tg_pen_id = ? AND tg_chat_id = ?),
			       EXISTS(SELECT 1 FROM chat_members WHERE user_id = ? AND chat_id = ?)`,
			userID, specificChatID, userID, specificChatID).Scan(&player, &member)
		if err != nil {
			t.Fatalf("check foreign command sender: %v", err)
		}
		if player || member {
			t.Fatalf("foreign bot command recorded sender in pens=%t, chat_members=%t", player, member)
		}
	})

	t.Run("UserJoinEventRegistration", func(t *testing.T) {
		dispatch(models.Update{
			ID: 13,
			Message: &models.Message{
				ID:   13,
				Chat: models.Chat{ID: specificChatID, Type: models.ChatTypeGroup},
				From: &models.User{ID: 55555555, Username: "testuser"},
				NewChatMembers: []models.User{
					{ID: 55555555, Username: "testuser"},
				},
			},
		})

		reply := nextReply(t)
		if !strings.Contains(reply.Text, "Велком") {
			t.Fatalf("expected welcome message on join, got %q", reply.Text)
		}
		if got := penLengthOf(t, 55555555); got != 5 {
			t.Fatalf("joined user pen_length = %d, want 5", got)
		}
	})

	t.Run("UserLeaveEventNoRegistration", func(t *testing.T) {
		dispatch(models.Update{
			ID: 14,
			Message: &models.Message{
				ID:             14,
				Chat:           models.Chat{ID: specificChatID, Type: models.ChatTypeGroup},
				From:           &models.User{ID: 66666666, Username: "testuser"},
				LeftChatMember: &models.User{ID: 66666666, Username: "testuser"},
			},
		})

		assertNoReply(t)
		var penLength int
		if err := db.QueryRow("SELECT pen_length FROM pens WHERE tg_pen_id = ? AND tg_chat_id = ?", 66666666, specificChatID).Scan(&penLength); err == nil {
			t.Fatalf("user should not be registered on leave event")
		}
	})
}

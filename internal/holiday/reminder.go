package holiday

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/url"
	"time"

	telegram "github.com/go-telegram/bot"
)

const chineseNewYearReminderKind = "chinese_new_year_dates"

// ChineseNewYearReminderDue сообщает, пора ли напомнить про даты китайского
// Нового года: они не заданы, а до самой ранней возможной даты осталась неделя.
// Окно закрывается в конце февраля, позже напоминать уже бессмысленно.
func ChineseNewYearReminderDue(now time.Time) bool {
	local := now.In(Location())
	if _, ok := ChineseNewYearDate(local.Year()); ok {
		return false
	}
	return (local.Month() == time.January && local.Day() >= ChineseNewYearReminderDay) ||
		local.Month() == time.February
}

// AnnounceMissingChineseNewYearDates пишет в чат один раз в год, если даты
// китайского Нового года не заданы. Транзакция защищает от двойной отправки
// и откатывается, если Telegram вернул ошибку.
func AnnounceMissingChineseNewYearDates(db *sql.DB, bot *telegram.Bot, botID, chatID int64, now time.Time) error {
	if !ChineseNewYearReminderDue(now) {
		return nil
	}
	year := now.In(Location()).Year()

	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin holiday reminder: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	result, err := tx.Exec(`
		INSERT INTO holiday_reminders (bot_id, chat_id, kind, year)
		VALUES (?, ?, ?, ?) ON CONFLICT (bot_id, chat_id, kind, year) DO NOTHING`,
		botID, chatID, chineseNewYearReminderKind, year)
	if err != nil {
		return fmt.Errorf("record holiday reminder: %w", err)
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check holiday reminder: %w", err)
	}
	if inserted == 0 {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	text := fmt.Sprintf("Эй админ, не заданы даты китайского нового года на %d год, когда будем отмечать? 🏮", year)
	if _, err := bot.SendMessage(ctx, &telegram.SendMessageParams{ChatID: chatID, Text: text}); err != nil {
		var requestErr *url.Error
		if errors.As(err, &requestErr) {
			// Telegram request URLs contain the bot token.
			err = requestErr.Err
		}
		return fmt.Errorf("send holiday reminder for %d: %w", year, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit holiday reminder for %d: %w", year, err)
	}
	return nil
}

// StartReminderRoutine проверяет необходимость напоминания при старте
// и затем раз в час.
func StartReminderRoutine(db *sql.DB, bot *telegram.Bot, botID, chatID int64) {
	go func() {
		for {
			if err := AnnounceMissingChineseNewYearDates(db, bot, botID, chatID, time.Now()); err != nil {
				log.Printf("Holiday reminder failed: %v", err)
			}
			time.Sleep(time.Hour)
		}
	}()
}

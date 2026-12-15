package tg

import (
	"context"
	"database/sql"
	"log"
	"time"

	telegram "github.com/go-telegram/bot"
)

type penUserRow struct {
	userID  int64
	chatID  int64
	oldName sql.NullString
}

func loadPenUsersForRefresh(db *sql.DB) ([]penUserRow, error) {
	rows, err := db.Query("SELECT tg_pen_id, tg_chat_id, pen_name FROM pens WHERE tg_pen_id > 0")
	if err != nil {
		log.Printf("RefreshUsernames: failed to query pens: %v", err)
		return nil, err
	}
	defer func() {
		if err := rows.Close(); err != nil {
			log.Printf("RefreshUsernames: failed to close rows: %v", err)
		}
	}()

	var users []penUserRow
	for rows.Next() {
		var u penUserRow
		if err := rows.Scan(&u.userID, &u.chatID, &u.oldName); err != nil {
			log.Printf("RefreshUsernames: row scan error: %v", err)
			continue
		}
		users = append(users, u)
	}

	if err := rows.Err(); err != nil {
		log.Printf("RefreshUsernames: rows iteration error: %v", err)
		return nil, err
	}

	return users, nil
}

// RefreshUsernames пробегает всех пользователей в таблице pens и обновляет pen_name,
// если Telegram API вернул отличный username. В случае ошибки оставляет прежний.
func RefreshUsernames(db *sql.DB, bot *telegram.Bot) error {
	users, err := loadPenUsersForRefresh(db)
	if err != nil {
		return err
	}

	for _, u := range users {
		member, err := bot.GetChatMember(context.Background(), &telegram.GetChatMemberParams{ChatID: u.chatID, UserID: u.userID})
		if err != nil {
			log.Printf("RefreshUsernames: GetChatMember failed for user %d in chat %d: %v", u.userID, u.chatID, err)
			time.Sleep(100 * time.Millisecond)
			continue
		}

		user := MemberUser(*member)
		if user == nil || user.Username == "" {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		newName := user.Username

		if !u.oldName.Valid || newName != u.oldName.String {
			_, err := db.Exec("UPDATE pens SET pen_name = ? WHERE tg_pen_id = ? AND tg_chat_id = ?", newName, u.userID, u.chatID)
			if err != nil {
				log.Printf("RefreshUsernames: failed to update pen_name for user %d chat %d: %v", u.userID, u.chatID, err)
			} else {
				log.Printf("RefreshUsernames: updated pen_name for user %d in chat %d: %s -> %s", u.userID, u.chatID, u.oldName.String, newName)
			}
		}

		time.Sleep(100 * time.Millisecond)
	}

	return nil
}

// StartPenNameUpdateRoutine запускает горутину для еженедельного актуализирования pen_name.
func StartPenNameUpdateRoutine(db *sql.DB, bot *telegram.Bot) {
	go func() {
		log.Printf("Pen name update routine started")

		now := time.Now()
		daysUntilMonday := (1 - int(now.Weekday()) + 7) % 7
		if daysUntilMonday == 0 && now.Hour() >= 6 {
			daysUntilMonday = 7
		}

		nextMonday := now.AddDate(0, 0, daysUntilMonday)
		nextMonday = time.Date(nextMonday.Year(), nextMonday.Month(), nextMonday.Day(), 6, 0, 0, 0, nextMonday.Location())

		timeUntilNext := time.Until(nextMonday)
		log.Printf("Pen name update routine will start at: %s (in %v)", nextMonday.Format("2006-01-02 15:04:05"), timeUntilNext)
		time.Sleep(timeUntilNext)

		for {
			log.Printf("Starting pen name update job...")

			if err := RefreshUsernames(db, bot); err != nil {
				log.Printf("Error updating pen names: %v", err)
			} else {
				log.Printf("Pen names updated successfully")
			}

			log.Printf("Next pen name update will run in 7 days")
			time.Sleep(7 * 24 * time.Hour)
		}
	}()
}

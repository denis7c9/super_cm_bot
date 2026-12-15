package storage

import (
	"database/sql"
	"log"
	"time"
)

// ArchiveInactiveUsers помечает пользователей как неактивных, если они не обновлялись 180 дней.
// Пока пользователь не крутил /pen (pen_last_update_at = NULL), срок считается от даты
// регистрации; запись без обеих дат архивируется как легаси.
func ArchiveInactiveUsers(db *sql.DB) error {
	cutoffDate := time.Now().AddDate(0, 0, -180)

	log.Printf("Starting archive process for users inactive since: %s", cutoffDate.Format("2006-01-02"))

	query := `
        UPDATE pens
        SET is_active = FALSE
        WHERE (COALESCE(pen_last_update_at, registered_at) IS NULL
            OR COALESCE(pen_last_update_at, registered_at) < ?)
        AND is_active = TRUE
    `

	result, err := db.Exec(query, cutoffDate)
	if err != nil {
		log.Printf("Error archiving inactive users: %v", err)
		return err
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		log.Printf("Error getting rows affected: %v", err)
		return err
	}

	log.Printf("Successfully archived %d inactive users", rowsAffected)
	return nil
}

// StartArchiveRoutine запускает горутину для еженедельного архивирования.
func StartArchiveRoutine(db *sql.DB) {
	go func() {
		log.Printf("Archive routine started")

		now := time.Now()
		daysUntilTuesday := (2 - int(now.Weekday()) + 7) % 7
		if daysUntilTuesday == 0 && now.Hour() >= 6 {
			daysUntilTuesday = 7
		}

		nextTuesday := now.AddDate(0, 0, daysUntilTuesday)
		nextTuesday = time.Date(nextTuesday.Year(), nextTuesday.Month(), nextTuesday.Day(), 6, 0, 0, 0, nextTuesday.Location())

		timeUntilNext := time.Until(nextTuesday)
		log.Printf("Archive routine will start at: %s (in %v)", nextTuesday.Format("2006-01-02 15:04:05"), timeUntilNext)
		time.Sleep(timeUntilNext)

		for {
			log.Printf("Starting archive job...")

			if err := ArchiveInactiveUsers(db); err != nil {
				log.Printf("Error in archive routine: %v", err)
			} else {
				log.Printf("Archive completed successfully")
			}

			log.Printf("Next archive job will run in 7 days")
			time.Sleep(7 * 24 * time.Hour)
		}
	}()
}

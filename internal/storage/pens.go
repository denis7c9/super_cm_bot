package storage

import (
	"database/sql"
	"fmt"
	"log"
	"time"
)

type Pen struct {
	Size           int
	LastUpdateTime time.Time
}

type Member struct {
	ID   int64
	Name string
}

// RegisterUser добавляет нового участника в таблицу pens с начальным размером 5 см.
func RegisterUser(db *sql.DB, userID, chatID int64, userName string) error {
	stmt, err := db.Prepare(`
		INSERT INTO pens (pen_name, tg_pen_id, tg_chat_id, pen_length, handsome_count, unhandsome_count, pen_last_update_at, registered_at)
		VALUES (?, ?, ?, ?, 0, 0, NULL, ?)
	`)
	if err != nil {
		return fmt.Errorf("prepare insert user: %w", err)
	}
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			log.Printf("Error closing statement: %v", closeErr)
		}
	}()

	if _, err := stmt.Exec(userName, userID, chatID, 5, time.Now()); err != nil {
		return fmt.Errorf("insert user: %w", err)
	}
	return nil
}

// UserExists проверяет наличие пользователя в базе данных.
func UserExists(db *sql.DB, userID int64, chatID int64) (bool, error) {
	var exists bool
	query := `SELECT EXISTS(SELECT 1 FROM pens WHERE tg_pen_id = ? AND tg_chat_id = ?)`
	err := db.QueryRow(query, userID, chatID).Scan(&exists)
	if err != nil {
		return false, err
	}
	return exists, nil
}

// GetUserIDByUsername получает ID пользователя по его username.
func GetUserIDByUsername(db *sql.DB, username string) (int, error) {
	var userID int
	err := db.QueryRow("SELECT tg_pen_id FROM pens WHERE pen_name = ?", username).Scan(&userID)
	if err != nil {
		return 0, err
	}
	log.Printf("User ID retrieved successfully for username: %s, user ID: %d", username, userID)
	return userID, nil
}

// GetPenNames получает все значения pen_name из таблицы pens для активных пользователей.
func GetPenNames(db *sql.DB, chatID int64) ([]Member, error) {
	rows, err := db.Query("SELECT tg_pen_id, pen_name FROM pens WHERE tg_chat_id = ? AND is_active = TRUE", chatID)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			log.Printf("Error closing rows: %v", closeErr)
		}
	}()

	var members []Member
	for rows.Next() {
		var member Member
		err := rows.Scan(&member.ID, &member.Name)
		if err != nil {
			return nil, err
		}
		members = append(members, member)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	log.Printf("Active members list: %v", members)
	return members, nil
}

// GetUserPen получает значения pen_length и pen_last_update_at из базы данных.
func GetUserPen(db *sql.DB, userID int64, chatID int64) (Pen, error) {
	var currentSize int
	var lastUpdate sql.NullTime
	err := db.QueryRow("SELECT pen_length, pen_last_update_at FROM pens WHERE tg_pen_id = ? AND tg_chat_id = ?", userID, chatID).Scan(&currentSize, &lastUpdate)
	if err != nil {
		log.Printf("Error querying user pen: %v", err)
		return Pen{}, err
	}
	log.Printf("User pen retrieved successfully")
	return Pen{Size: currentSize, LastUpdateTime: lastUpdate.Time}, nil
}

// UpdateUserPen обновляет значения pen_length, pen_last_update_at и отмечает пользователя как активного.
func UpdateUserPen(db *sql.DB, userID int64, chatID int64, newSize int) error {
	_, err := db.Exec("UPDATE pens SET pen_length = ?, pen_last_update_at = ?, is_active = TRUE WHERE tg_pen_id = ? AND tg_chat_id = ?", newSize, time.Now(), userID, chatID)
	if err != nil {
		log.Printf("Error updating pen size, last update time and active status: %v", err)
		return err
	}
	log.Printf("Successfully updated pen size, last update time and active status for userID: %d, chatID: %d, newSize: %d", userID, chatID, newSize)
	return nil
}

// SwapUserPen меняет размеры двух игроков. Только инициатор тратит свой спин.
// Если в чате нет другого активного игрока, возвращает sql.ErrNoRows.
func SwapUserPen(db *sql.DB, userID, chatID int64, currentSize int) (Member, int, error) {
	tx, err := db.Begin()
	if err != nil {
		return Member{}, 0, err
	}
	defer func() { _ = tx.Rollback() }()

	var partner Member
	var newSize int
	err = tx.QueryRow(`
		SELECT tg_pen_id, COALESCE(pen_name, ''), pen_length FROM pens
		WHERE tg_chat_id = ? AND tg_pen_id != ? AND is_active = TRUE
		ORDER BY RANDOM() LIMIT 1`, chatID, userID).Scan(&partner.ID, &partner.Name, &newSize)
	if err != nil {
		return Member{}, 0, err
	}

	res, err := tx.Exec(`
		UPDATE pens SET
			pen_length = CASE WHEN tg_pen_id = ? THEN ? ELSE ? END,
			pen_last_update_at = CASE WHEN tg_pen_id = ? THEN ? ELSE pen_last_update_at END,
			is_active = TRUE
		WHERE tg_chat_id = ? AND ((tg_pen_id = ? AND pen_length = ?) OR tg_pen_id = ?)`,
		userID, newSize, currentSize, userID, time.Now(), chatID, userID, currentSize, partner.ID)
	if err != nil {
		return Member{}, 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Member{}, 0, err
	}
	if n != 2 {
		return Member{}, 0, fmt.Errorf("swap: expected to update 2 players, updated %d", n)
	}
	return partner, newSize, tx.Commit()
}

// GetGigaLastUpdateTime получает время последнего обновления для команды /giga.
func GetGigaLastUpdateTime(db *sql.DB, chatID int64) (time.Time, error) {
	var lastUpdateText sql.NullString
	err := db.QueryRow("SELECT MAX(handsome_last_update_at) FROM pens WHERE tg_chat_id = ?", chatID).Scan(&lastUpdateText)
	if err != nil {
		log.Printf("Error querying last update time: %v", err)
		return time.Time{}, err
	}
	log.Printf("Last update time retrieved successfully")
	if lastUpdateText.Valid {
		lastUpdate, err := time.Parse(SQLiteTimestampLayout, lastUpdateText.String)
		if err != nil {
			log.Printf("Error parsing last update time: %v", err)
			return time.Time{}, err
		}
		log.Printf("Last update time parsed successfully")
		return lastUpdate, nil
	}
	log.Printf("Last update time is empty")
	return time.Time{}, nil
}

// GetUnhandsomeLastUpdateTime получает время последнего обновления для команды /unhandsome.
func GetUnhandsomeLastUpdateTime(db *sql.DB, chatID int64) (time.Time, error) {
	var lastUpdateText sql.NullString
	err := db.QueryRow("SELECT MAX(unhandsome_last_update_at) FROM pens WHERE tg_chat_id = ?", chatID).Scan(&lastUpdateText)
	if err != nil {
		log.Printf("Error querying last update time: %v", err)
		return time.Time{}, err
	}
	log.Printf("Last update time retrieved successfully")
	if lastUpdateText.Valid {
		lastUpdate, err := time.Parse(SQLiteTimestampLayout, lastUpdateText.String)
		if err != nil {
			log.Printf("Error parsing last update time: %v", err)
			return time.Time{}, err
		}
		log.Printf("Last update time parsed successfully")
		return lastUpdate, nil
	}
	log.Printf("Last update time is empty")
	return time.Time{}, nil
}

// UpdateGiga обновляет значения handsome_count и handsome_last_update_at в базе данных.
func UpdateGiga(db *sql.DB, newSize int, userID int64, chatID int64) error {
	tx, err := db.Begin()
	if err != nil {
		log.Printf("Error starting transaction: %v", err)
		return err
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.Exec("UPDATE pens SET pen_length = ?, handsome_count = handsome_count + 1 WHERE tg_pen_id = ? AND tg_chat_id = ?", newSize, userID, chatID)
	if err != nil {
		log.Printf("Error updating giga count: %v", err)
		return err
	}

	if err := UpdateGigaLastUpdate(tx, chatID); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		log.Printf("Error committing transaction: %v", err)
		return err
	}

	log.Printf("Successfully updated giga count for userID: %d, chatID: %d, newSize: %d", userID, chatID, newSize)
	return nil
}

func UpdateGigaLastUpdate(db SQLExecutor, chatID int64) error {
	dbStatement := "UPDATE pens SET handsome_last_update_at = ? WHERE tg_chat_id = ?"
	if _, err := db.Exec(dbStatement, time.Now(), chatID); err != nil {
		log.Printf("Error updating handsome last_update_at: %v", err)
		return err
	}
	log.Printf("Successfully updated handsome last_update_at for chatID: %d,", chatID)
	return nil
}

// UpdateUnhandsome обновляет значения unhandsome_count и unhandsome_last_update_at в базе данных.
func UpdateUnhandsome(db *sql.DB, newSize int, userID int64, chatID int64) error {
	tx, err := db.Begin()
	if err != nil {
		log.Printf("Error starting transaction: %v", err)
		return err
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.Exec("UPDATE pens SET pen_length = ?, unhandsome_count = unhandsome_count + 1 WHERE tg_pen_id = ? AND tg_chat_id = ?", newSize, userID, chatID)
	if err != nil {
		log.Printf("Error updating unhandsome count and last_update_at: %v", err)
		return err
	}

	if err := UpdateUnhandsomeLastUpdate(tx, chatID); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		log.Printf("Error committing transaction: %v", err)
		return err
	}

	log.Printf("Successfully updated unhandsome count and last_update_at for userID: %d, chatID: %d, newSize: %d", userID, chatID, newSize)
	return nil
}

func UpdateUnhandsomeLastUpdate(db SQLExecutor, chatID int64) error {
	dbStatement := "UPDATE pens SET unhandsome_last_update_at = ? WHERE tg_chat_id = ?"
	if _, err := db.Exec(dbStatement, time.Now(), chatID); err != nil {
		log.Printf("Error updating unhandsome last_update_at: %v", err)
		return err
	}
	log.Printf("Successfully updated unhandsome last_update_at for chatID: %d,", chatID)
	return nil
}

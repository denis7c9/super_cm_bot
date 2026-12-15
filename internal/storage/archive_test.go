package storage_test

import (
	"database/sql"
	"testing"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/storage"
)

func insertPen(t *testing.T, db *sql.DB, userID, chatID int64, lastUpdateAt interface{}) {
	t.Helper()
	var err error
	if lastUpdateAt == nil {
		_, err = db.Exec(
			`INSERT INTO pens (pen_name, tg_pen_id, tg_chat_id, pen_length, handsome_count, unhandsome_count) VALUES (?, ?, ?, 5, 0, 0)`,
			"user", userID, chatID,
		)
	} else {
		_, err = db.Exec(
			`INSERT INTO pens (pen_name, tg_pen_id, tg_chat_id, pen_length, handsome_count, unhandsome_count, pen_last_update_at) VALUES (?, ?, ?, 5, 0, 0, ?)`,
			"user", userID, chatID, lastUpdateAt,
		)
	}
	if err != nil {
		t.Fatalf("insertPen: %v", err)
	}
}

func isActiveFor(t *testing.T, db *sql.DB, userID, chatID int64) bool {
	t.Helper()
	var active bool
	err := db.QueryRow("SELECT is_active FROM pens WHERE tg_pen_id = ? AND tg_chat_id = ?", userID, chatID).Scan(&active)
	if err != nil {
		t.Fatalf("isActiveFor(%d): %v", userID, err)
	}
	return active
}

func setRegisteredAt(t *testing.T, db *sql.DB, userID int64, at time.Time) {
	t.Helper()
	if _, err := db.Exec("UPDATE pens SET registered_at = ? WHERE tg_pen_id = ?", at, userID); err != nil {
		t.Fatalf("setRegisteredAt: %v", err)
	}
}

func TestArchiveInactiveUsers_OldUserGetsArchived(t *testing.T) {
	db := setupTestDB(t)
	old := time.Now().AddDate(0, 0, -181).Format(storage.SQLiteTimestampLayout)
	insertPen(t, db, 1, 100, old)

	if err := storage.ArchiveInactiveUsers(db); err != nil {
		t.Fatalf("ArchiveInactiveUsers: %v", err)
	}
	if isActiveFor(t, db, 1, 100) {
		t.Fatal("expected user to be archived (is_active=FALSE), but is_active=TRUE")
	}
}

func TestArchiveInactiveUsers_RecentUserStaysActive(t *testing.T) {
	db := setupTestDB(t)
	recent := time.Now().AddDate(0, 0, -1).Format(storage.SQLiteTimestampLayout)
	insertPen(t, db, 2, 100, recent)

	if err := storage.ArchiveInactiveUsers(db); err != nil {
		t.Fatalf("ArchiveInactiveUsers: %v", err)
	}
	if !isActiveFor(t, db, 2, 100) {
		t.Fatal("expected recent user to stay active, but is_active=FALSE")
	}
}

func TestArchiveInactiveUsers_NullLastUpdateArchived(t *testing.T) {
	db := setupTestDB(t)
	insertPen(t, db, 3, 100, nil)

	if err := storage.ArchiveInactiveUsers(db); err != nil {
		t.Fatalf("ArchiveInactiveUsers: %v", err)
	}
	if isActiveFor(t, db, 3, 100) {
		t.Fatal("user with NULL pen_last_update_at should be archived")
	}
}

func TestArchiveInactiveUsers_AlreadyInactiveUnchanged(t *testing.T) {
	db := setupTestDB(t)
	old := time.Now().AddDate(0, 0, -200).Format(storage.SQLiteTimestampLayout)
	insertPen(t, db, 4, 100, old)
	if _, err := db.Exec("UPDATE pens SET is_active = FALSE WHERE tg_pen_id = 4 AND tg_chat_id = 100"); err != nil {
		t.Fatalf("setup: %v", err)
	}

	if err := storage.ArchiveInactiveUsers(db); err != nil {
		t.Fatalf("ArchiveInactiveUsers: %v", err)
	}
	if isActiveFor(t, db, 4, 100) {
		t.Fatal("already-inactive user should remain inactive")
	}
}

func TestArchiveInactiveUsers_179DaysNotArchived(t *testing.T) {
	db := setupTestDB(t)
	recent := time.Now().AddDate(0, 0, -179).Format(storage.SQLiteTimestampLayout)
	insertPen(t, db, 5, 100, recent)

	if err := storage.ArchiveInactiveUsers(db); err != nil {
		t.Fatalf("ArchiveInactiveUsers: %v", err)
	}
	if !isActiveFor(t, db, 5, 100) {
		t.Fatal("user active 179 days ago should not be archived")
	}
}

func TestArchiveInactiveUsers_NewRegistrationWithoutSpinStaysActive(t *testing.T) {
	db := setupTestDB(t)
	insertPen(t, db, 10, 100, nil)
	setRegisteredAt(t, db, 10, time.Now())

	if err := storage.ArchiveInactiveUsers(db); err != nil {
		t.Fatalf("ArchiveInactiveUsers: %v", err)
	}
	if !isActiveFor(t, db, 10, 100) {
		t.Fatal("freshly registered user without a spin must stay active")
	}
}

func TestArchiveInactiveUsers_OldRegistrationWithoutSpinArchived(t *testing.T) {
	db := setupTestDB(t)
	insertPen(t, db, 11, 100, nil)
	setRegisteredAt(t, db, 11, time.Now().AddDate(0, 0, -181))

	if err := storage.ArchiveInactiveUsers(db); err != nil {
		t.Fatalf("ArchiveInactiveUsers: %v", err)
	}
	if isActiveFor(t, db, 11, 100) {
		t.Fatal("user registered 181 days ago without a spin should be archived")
	}
}

func TestMigration7_BackfillsRegisteredAt(t *testing.T) {
	db := setupTestDB(t)
	if _, err := db.Exec("ALTER TABLE pens DROP COLUMN registered_at"); err != nil {
		t.Fatalf("drop column: %v", err)
	}
	if _, err := db.Exec("DELETE FROM migrations WHERE id = 7"); err != nil {
		t.Fatalf("delete migration record: %v", err)
	}
	spun := time.Now().AddDate(0, 0, -30).Format(storage.SQLiteTimestampLayout)
	insertPen(t, db, 20, 100, spun)
	insertPen(t, db, 21, 100, nil)

	if err := storage.RunMigrations(db); err != nil {
		t.Fatalf("RunMigrations: %v", err)
	}

	var spunReg, nullReg sql.NullString
	if err := db.QueryRow("SELECT registered_at FROM pens WHERE tg_pen_id = 20").Scan(&spunReg); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT registered_at FROM pens WHERE tg_pen_id = 21").Scan(&nullReg); err != nil {
		t.Fatal(err)
	}
	if !spunReg.Valid || spunReg.String == "" || !nullReg.Valid || nullReg.String == "" {
		t.Fatalf("registered_at must be backfilled, got %+v / %+v", spunReg, nullReg)
	}

	if err := storage.ArchiveInactiveUsers(db); err != nil {
		t.Fatalf("ArchiveInactiveUsers: %v", err)
	}
	if !isActiveFor(t, db, 21, 100) {
		t.Fatal("legacy NULL user gets a 180-day grace period after migration")
	}
}

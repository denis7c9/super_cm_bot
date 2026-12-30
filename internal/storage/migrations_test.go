package storage_test

import (
	"database/sql"
	"testing"
	"time"

	"github.com/denis7c9/super_cm_bot/internal/storage"
	"github.com/denis7c9/super_cm_bot/internal/testutil"
	_ "github.com/mattn/go-sqlite3"
)

func TestRunMigrations(t *testing.T) {
	// Настраиваем тестовую среду
	_, teardown := testutil.SetupTestEnvironment(t, false)
	defer teardown()

	// Инициализируем базу данных
	db, err := storage.InitDB()
	if err != nil {
		t.Fatalf("Failed to initialize database: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Fatalf("Error closing database: %v", err)
		}
	}()

	// Проверяем, что таблица migrations создана
	var tableName string
	err = db.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name='migrations';").Scan(&tableName)
	if err != nil {
		t.Fatalf("Table 'migrations' does not exist: %v", err)
	}
	if tableName != "migrations" {
		t.Fatalf("Expected table name 'migrations', but got %s", tableName)
	}

	// Проверяем, что миграции были применены
	var count int
	err = db.QueryRow("SELECT COUNT(*) FROM migrations").Scan(&count)
	if err != nil {
		t.Fatalf("Failed to count migrations: %v", err)
	}
	if count != 13 {
		t.Fatalf("Expected 13 migrations to be applied, but count is %d", count)
	}

	// Проверяем, что колонка is_active добавлена в таблицу pens
	rows, err := db.Query("PRAGMA table_info(pens)")
	if err != nil {
		t.Fatalf("Failed to get table info: %v", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			t.Fatalf("Error closing rows: %v", err)
		}
	}()

	var hasIsActiveColumn bool
	for rows.Next() {
		var cid int
		var name, dataType string
		var notNull, defaultValue, pk interface{}

		err := rows.Scan(&cid, &name, &dataType, &notNull, &defaultValue, &pk)
		if err != nil {
			t.Fatalf("Failed to scan column info: %v", err)
		}

		if name == "is_active" {
			hasIsActiveColumn = true
			if dataType != "BOOLEAN" {
				t.Errorf("Expected is_active column type to be BOOLEAN, but got %s", dataType)
			}
			_ = rows.Close()
			break
		}
	}

	if !hasIsActiveColumn {
		t.Fatalf("Column 'is_active' was not added to pens table")
	}

	err = db.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name='gemini_memories';").Scan(&tableName)
	if err != nil {
		t.Fatalf("Table 'gemini_memories' does not exist: %v", err)
	}
	if tableName != "gemini_memories" {
		t.Fatalf("Expected table name 'gemini_memories', but got %s", tableName)
	}

	err = db.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name='gemini_user_facts';").Scan(&tableName)
	if err != nil {
		t.Fatalf("Table 'gemini_user_facts' does not exist: %v", err)
	}
	if tableName != "gemini_user_facts" {
		t.Fatalf("Expected table name 'gemini_user_facts', but got %s", tableName)
	}

	err = db.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name='reminders';").Scan(&tableName)
	if err != nil {
		t.Fatalf("Table 'reminders' does not exist: %v", err)
	}
	if tableName != "reminders" {
		t.Fatalf("Expected table name 'reminders', but got %s", tableName)
	}

	for _, wantTable := range []string{"game_jokes", "game_joke_state"} {
		err = db.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name=?;", wantTable).Scan(&tableName)
		if err != nil {
			t.Fatalf("Table %q does not exist: %v", wantTable, err)
		}
		if tableName != wantTable {
			t.Fatalf("Expected table name %q, but got %s", wantTable, tableName)
		}
	}
}

func TestMigrationsIdempotency(t *testing.T) {
	// Настраиваем тестовую среду
	_, teardown := testutil.SetupTestEnvironment(t, false)
	defer teardown()

	// Инициализируем базу данных
	db, err := storage.InitDB()
	if err != nil {
		t.Fatalf("Failed to initialize database: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Fatalf("Error closing database: %v", err)
		}
	}()

	// Запускаем миграции первый раз
	err = storage.RunMigrations(db)
	if err != nil {
		t.Fatalf("First migration run failed: %v", err)
	}

	// Проверяем количество записей в таблице migrations
	var countAfterFirst int
	err = db.QueryRow("SELECT COUNT(*) FROM migrations").Scan(&countAfterFirst)
	if err != nil {
		t.Fatalf("Failed to count migrations after first run: %v", err)
	}

	// Запускаем миграции второй раз
	err = storage.RunMigrations(db)
	if err != nil {
		t.Fatalf("Second migration run failed: %v", err)
	}

	// Проверяем, что количество записей не изменилось
	var countAfterSecond int
	err = db.QueryRow("SELECT COUNT(*) FROM migrations").Scan(&countAfterSecond)
	if err != nil {
		t.Fatalf("Failed to count migrations after second run: %v", err)
	}

	if countAfterFirst != countAfterSecond {
		t.Fatalf("Migration was applied twice. Count after first: %d, count after second: %d", countAfterFirst, countAfterSecond)
	}
}

func TestMigrationWithError(t *testing.T) {
	// Настраиваем тестовую среду
	_, teardown := testutil.SetupTestEnvironment(t, false)
	defer teardown()

	// Создаем базу данных без использования InitDB (чтобы не создавать таблицу pens)
	db, err := sql.Open("sqlite3", "test.db")
	if err != nil {
		t.Fatalf("Failed to open database: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Fatalf("Error closing database: %v", err)
		}
	}()

	// Пытаемся запустить миграции на несуществующей таблице
	err = storage.RunMigrations(db)
	if err == nil {
		t.Fatalf("Expected migration to fail, but it succeeded")
	}

	// Проверяем, что запись о миграции не была добавлена
	var count int
	err = db.QueryRow("SELECT COUNT(*) FROM migrations WHERE id = 1").Scan(&count)
	if err != nil {
		// Это ожидаемо, так как миграция должна была провалиться
		t.Logf("Expected error querying migrations table: %v", err)
		return
	}

	if count != 0 {
		t.Fatalf("Expected no migration records, but found %d", count)
	}
}

func TestMigrationTimestamp(t *testing.T) {
	// Настраиваем тестовую среду
	_, teardown := testutil.SetupTestEnvironment(t, false)
	defer teardown()

	// Инициализируем базу данных
	db, err := storage.InitDB()
	if err != nil {
		t.Fatalf("Failed to initialize database: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Fatalf("Error closing database: %v", err)
		}
	}()

	// Получаем timestamp миграции
	var appliedAt string
	err = db.QueryRow("SELECT applied_at FROM migrations WHERE id = 1").Scan(&appliedAt)
	if err != nil {
		t.Fatalf("Failed to get migration timestamp: %v", err)
	}

	// Парсим timestamp
	parsedTime, err := time.Parse(time.RFC3339, appliedAt)
	if err != nil {
		t.Fatalf("Failed to parse migration timestamp: %v", err)
	}

	// Проверяем, что timestamp не старше 1 минуты
	if time.Since(parsedTime) > time.Minute {
		t.Fatalf("Migration timestamp is too old: %v", parsedTime)
	}
}

func TestMigrationTableStructure(t *testing.T) {
	// Настраиваем тестовую среду
	_, teardown := testutil.SetupTestEnvironment(t, false)
	defer teardown()

	// Инициализируем базу данных
	db, err := storage.InitDB()
	if err != nil {
		t.Fatalf("Failed to initialize database: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Fatalf("Error closing database: %v", err)
		}
	}()

	// Проверяем структуру таблицы migrations
	rows, err := db.Query("PRAGMA table_info(migrations)")
	if err != nil {
		t.Fatalf("Failed to get migrations table info: %v", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			t.Fatalf("Error closing rows: %v", err)
		}
	}()

	expectedColumns := map[string]string{
		"id":         "INTEGER",
		"name":       "TEXT",
		"applied_at": "TIMESTAMP",
	}

	foundColumns := make(map[string]string)
	for rows.Next() {
		var cid int
		var name, dataType string
		var notNull, defaultValue, pk interface{}

		err := rows.Scan(&cid, &name, &dataType, &notNull, &defaultValue, &pk)
		if err != nil {
			t.Fatalf("Failed to scan column info: %v", err)
		}

		foundColumns[name] = dataType
	}

	for expectedName, expectedType := range expectedColumns {
		if foundType, exists := foundColumns[expectedName]; !exists {
			t.Errorf("Expected column '%s' not found in migrations table", expectedName)
		} else if foundType != expectedType {
			t.Errorf("Expected column '%s' type to be '%s', but got '%s'", expectedName, expectedType, foundType)
		}
	}
}

func TestIsActiveColumnDefault(t *testing.T) {
	// Настраиваем тестовую среду
	_, teardown := testutil.SetupTestEnvironment(t, false)
	defer teardown()

	// Инициализируем базу данных
	db, err := storage.InitDB()
	if err != nil {
		t.Fatalf("Failed to initialize database: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Fatalf("Error closing database: %v", err)
		}
	}()

	// Вставляем тестового пользователя без указания is_active
	_, err = db.Exec("INSERT INTO pens (pen_name, tg_pen_id, tg_chat_id, pen_length) VALUES ('testuser', 12345, 67890, 10)")
	if err != nil {
		t.Fatalf("Failed to insert test user: %v", err)
	}

	// Проверяем, что is_active по умолчанию TRUE
	var isActive bool
	err = db.QueryRow("SELECT is_active FROM pens WHERE tg_pen_id = 12345").Scan(&isActive)
	if err != nil {
		t.Fatalf("Failed to query is_active: %v", err)
	}

	if !isActive {
		t.Fatalf("Expected is_active to be TRUE by default, but got FALSE")
	}
}

func TestMigration13UpgradesExistingV105GameJokeState(t *testing.T) {
	dbPath := t.TempDir() + "/v105.db"
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("open temp db: %v", err)
	}
	defer func() { _ = db.Close() }()

	// Simulate an existing v1.0.5 database with migrations 1..12 applied (no retry columns/table yet).
	if _, err := db.Exec(`
		CREATE TABLE migrations (
			id INTEGER PRIMARY KEY,
			name TEXT,
			applied_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE pens (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			pen_name TEXT,
			tg_pen_id INTEGER,
			tg_chat_id INTEGER,
			pen_length INTEGER DEFAULT 0,
			is_active BOOLEAN DEFAULT TRUE,
			registered_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE game_jokes (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			chat_id INTEGER NOT NULL,
			user_id INTEGER NOT NULL DEFAULT 0,
			category TEXT NOT NULL,
			text TEXT NOT NULL,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			expires_at TIMESTAMP NOT NULL
		);
		CREATE TABLE game_joke_state (
			chat_id INTEGER NOT NULL,
			user_id INTEGER NOT NULL DEFAULT 0,
			last_attempt_day TEXT NOT NULL DEFAULT '',
			last_generated_day TEXT NOT NULL DEFAULT '',
			forget_version INTEGER NOT NULL DEFAULT 0,
			blocked_until TEXT NOT NULL DEFAULT '',
			temp_429_count INTEGER NOT NULL DEFAULT 0,
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (chat_id, user_id)
		);
	`); err != nil {
		t.Fatalf("seed v1.0.5 schema: %v", err)
	}
	for id := 1; id <= 12; id++ {
		if _, err := db.Exec(`INSERT INTO migrations (id, name) VALUES (?, ?)`, id, "legacy"); err != nil {
			t.Fatalf("insert migration %d: %v", id, err)
		}
	}
	if _, err := db.Exec(
		`INSERT INTO game_joke_state (chat_id, user_id, last_attempt_day, last_generated_day, forget_version)
		VALUES (-100, 42, '2026-12-30', '', 3)`,
	); err != nil {
		t.Fatalf("seed v1.0.5 state: %v", err)
	}

	if err := storage.RunMigrations(db); err != nil {
		t.Fatalf("RunMigrations upgrade to 13 failed: %v", err)
	}

	st, err := storage.GetGameJokeFullState(db, -100, 42)
	if err != nil {
		t.Fatalf("GetGameJokeFullState after upgrade: %v", err)
	}
	if st.LastAttemptDay != "2026-12-30" || st.LastGeneratedDay != "" || st.ForgetVersion != 3 ||
		st.RetryEligibleDay != "" || st.RetryAttemptDay != "" || st.RetryForgetVersion != -1 {
		t.Fatalf("unexpected upgraded state: %+v", st)
	}

	if _, found, err := storage.GetGameJokeRetryPassState(db, -100, "2026-12-30"); err != nil || found {
		t.Fatalf("expected no retry pass row after upgrade, found=%v err=%v", found, err)
	}
}

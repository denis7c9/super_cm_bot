package storage

import (
	"database/sql"
	"log"
	"os"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

const SQLiteTimestampLayout = "2006-01-02 15:04:05Z07:00"

// SQLExecutor is an interface that wraps the Exec, Query, and QueryRow methods of sql.DB and sql.Tx.
type SQLExecutor interface {
	Exec(query string, args ...interface{}) (sql.Result, error)
	Query(query string, args ...interface{}) (*sql.Rows, error)
	QueryRow(query string, args ...interface{}) *sql.Row
}

// InitDB инициализирует базу данных.
func InitDB() (*sql.DB, error) {
	dbDir := "./data"

	if _, err := os.Stat(dbDir); os.IsNotExist(err) {
		err = os.MkdirAll(dbDir, os.ModePerm)
		if err != nil {
			log.Printf("Error creating directory: %v", err)
			return nil, err
		}
	}

	dbPath := "./data/pens.db"
	dsn := dbPath + "?_busy_timeout=5000"

	if _, err := os.Stat(dbPath); os.IsNotExist(err) {
		db, err := sql.Open("sqlite3", dsn)
		if err != nil {
			log.Printf("Error opening database: %v", err)
			return nil, err
		}
		db.SetMaxOpenConns(1)

		createTableQuery := `
		CREATE TABLE IF NOT EXISTS pens (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			pen_name TEXT,
			tg_pen_id INTEGER UNIQUE,
			tg_chat_id INTEGER,
			pen_length INTEGER,
			pen_last_update_at TIMESTAMP,
			handsome_count INTEGER,
			handsome_last_update_at TIMESTAMP,
			unhandsome_count INTEGER,
			unhandsome_last_update_at TIMESTAMP
		);`
		_, err = db.Exec(createTableQuery)
		if err != nil {
			if closeErr := db.Close(); closeErr != nil {
				log.Printf("Error closing database: %v", closeErr)
			}
			log.Printf("Error creating table: %v", err)
			return nil, err
		}

		createIndexQuery := `CREATE INDEX IF NOT EXISTS idx_pen_length ON pens(pen_length);`
		_, err = db.Exec(createIndexQuery)
		if err != nil {
			if closeErr := db.Close(); closeErr != nil {
				log.Printf("Error closing database: %v", closeErr)
			}
			log.Printf("Error creating index: %v", err)
			return nil, err
		}

		createIndexQuery = `CREATE INDEX IF NOT EXISTS idx_tg_pen_id ON pens(tg_pen_id);`
		_, err = db.Exec(createIndexQuery)
		if err != nil {
			if closeErr := db.Close(); closeErr != nil {
				log.Printf("Error closing database: %v", closeErr)
			}
			log.Printf("Error creating index: %v", err)
			return nil, err
		}

		err = RunMigrations(db)
		if err != nil {
			if closeErr := db.Close(); closeErr != nil {
				log.Printf("Error closing database: %v", closeErr)
			}
			log.Printf("Error running migrations: %v", err)
			return nil, err
		}

		_, err = db.Exec("PRAGMA journal_mode = WAL;")
		if err != nil {
			log.Printf("Error setting journal_mode: %v", err)
			return nil, err
		}

		log.Println("Database and table and index created successfully")
		return db, nil
	}

	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		log.Printf("Error opening database: %v", err)
		return nil, err
	}
	db.SetMaxOpenConns(1)

	createIndexQuery := `CREATE INDEX IF NOT EXISTS idx_pen_length ON pens(pen_length);`
	_, err = db.Exec(createIndexQuery)
	if err != nil {
		if closeErr := db.Close(); closeErr != nil {
			log.Printf("Error closing database: %v", closeErr)
		}
		log.Printf("Error creating index: %v", err)
		return nil, err
	}

	createIndexQuery = `CREATE INDEX IF NOT EXISTS idx_tg_pen_id ON pens(tg_pen_id);`
	_, err = db.Exec(createIndexQuery)
	if err != nil {
		if closeErr := db.Close(); closeErr != nil {
			log.Printf("Error closing database: %v", closeErr)
		}
		log.Printf("Error creating index: %v", err)
		return nil, err
	}

	log.Println("Index created successfully in existing database")

	err = RunMigrations(db)
	if err != nil {
		if closeErr := db.Close(); closeErr != nil {
			log.Printf("Error closing database: %v", closeErr)
		}
		log.Printf("Error running migrations: %v", err)
		return nil, err
	}

	_, err = db.Exec("PRAGMA journal_mode = WAL;")
	if err != nil {
		log.Printf("Error setting journal_mode: %v", err)
		return nil, err
	}

	log.Println("Database opened successfully")
	return db, nil
}

// CheckPenLength проверяет значения pen_length и пишет в лог, если больше половины значений равны 5.
func CheckPenLength(db *sql.DB) {
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for range ticker.C {
			var totalCount, count5 int
			err := db.QueryRow(`
                SELECT
                    COUNT(*) AS total_count,
                    SUM(CASE WHEN pen_length = 5 THEN 1 ELSE 0 END) AS count5
                FROM pens
            `).Scan(&totalCount, &count5)
			if err != nil {
				log.Printf("Failed to query pen_length: %v", err)
				continue
			}

			if totalCount > 0 && count5 > totalCount/2 {
				log.Println("База обнулилась: больше половины значений pen_length равны 5")
			}
		}
	}()
}

// CheckIntegrity checks database integrity periodically and logs the result.
func CheckIntegrity(db *sql.DB) {
	go func() {
		ticker := time.NewTicker(1 * time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			_, err := db.Exec("PRAGMA integrity_check;")
			if err != nil {
				log.Printf("Integrity check FAILED!!!!: %v", err)
			} else {
				log.Println("Integrity check passed")
			}
		}
	}()
}

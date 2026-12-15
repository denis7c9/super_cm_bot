package storage

import (
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// StartBackupRoutine запускает процесс резервного копирования.
func StartBackupRoutine(_ *sql.DB, mutex *sync.Mutex) {
	go func() {
		ticker := time.NewTicker(1 * time.Hour)
		defer ticker.Stop()

		for range ticker.C {
			mutex.Lock()

			if err := backupDatabase(); err != nil {
				log.Printf("Ошибка при резервном копировании базы данных: %v", err)
			} else {
				log.Println("Резервное копирование завершено успешно")
			}

			mutex.Unlock()

			log.Println("Ожидание 1 час перед следующим резервным копированием...")
		}
	}()
}

// backupDatabase создает резервную копию базы данных SQLite.
func backupDatabase() error {
	source := "./data/pens.db"
	backupDir := "backups"

	timestamp := time.Now().Format("20060102_150405")
	backupFile := filepath.Join(backupDir, "database_backup_"+timestamp+".db")

	if _, err := os.Stat(backupDir); os.IsNotExist(err) {
		if err := os.MkdirAll(backupDir, 0755); err != nil {
			log.Printf("Cannot create backup directory: %s, error: %v", backupDir, err)
			return err
		}
	}

	if err := removeOldBackups(backupDir); err != nil {
		return fmt.Errorf("failed to remove old backups: %v", err)
	}

	if _, err := os.Stat(source); os.IsNotExist(err) {
		log.Printf("Database file does not exist: %s", source)
		return fmt.Errorf("database file does not exist: %s", source)
	}

	srcDB, err := sql.Open("sqlite3", source)
	if err != nil {
		return fmt.Errorf("failed to open source database: %v", err)
	}
	defer func() {
		if closeErr := srcDB.Close(); closeErr != nil {
			log.Printf("Error closing source database: %v", closeErr)
		}
	}()

	_, err = srcDB.Exec(fmt.Sprintf("VACUUM INTO '%s';", backupFile))
	if err != nil {
		return fmt.Errorf("failed to backup database: %v", err)
	}

	log.Printf("Backup created successfully at %s", backupFile)
	return nil
}

// removeOldBackups удаляет старые резервные копии, если общий размер всех резервных копий превышает 10 МБ.
func removeOldBackups(backupDir string) error {
	const maxSize = 10 * 1024 * 1024 // 10 МБ

	files, err := os.ReadDir(backupDir)
	if err != nil {
		return fmt.Errorf("failed to read backup directory: %v", err)
	}

	var totalSize int64
	for _, file := range files {
		if info, err := file.Info(); err == nil && !info.IsDir() {
			totalSize += info.Size()
		}
	}

	if totalSize <= maxSize {
		return nil
	}

	sort.Slice(files, func(i, j int) bool {
		infoI, _ := files[i].Info()
		infoJ, _ := files[j].Info()
		return infoI.ModTime().Before(infoJ.ModTime())
	})

	for _, file := range files {
		info, err := file.Info()
		if err != nil || info.IsDir() {
			continue
		}
		filePath := filepath.Join(backupDir, file.Name())
		if err := os.Remove(filePath); err != nil {
			return fmt.Errorf("failed to remove file: %v", err)
		}
		log.Printf("Removed old backup file: %s", filePath)
		totalSize -= info.Size()
		if totalSize <= maxSize {
			break
		}
	}

	return nil
}

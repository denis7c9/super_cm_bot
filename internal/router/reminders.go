package router

import (
	"database/sql"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/reminder"
	"github.com/denis1011101/super_cm_bot/internal/tg"
	"github.com/go-telegram/bot/models"
)

// ShowReminders выводит список активных (ещё не отправленных) напоминаний чата.
func ShowReminders(update models.Update, messenger *tg.Messenger, db *sql.DB) {
	if update.Message == nil || update.Message.Chat.ID == 0 {
		return
	}
	reminders, err := reminder.ListPending(db, update.Message.Chat.ID)
	if err != nil {
		log.Printf("ShowReminders: failed to list reminders: %v", err)
		messenger.SendMessage(update.Message.Chat.ID, "Не получилось достать список напоминаний.", update.Message.ID)
		return
	}
	if len(reminders) == 0 {
		messenger.SendMessage(update.Message.Chat.ID, "Активных напоминаний нет.", update.Message.ID)
		return
	}

	loc := reminder.Location()
	now := time.Now().In(loc)
	var b strings.Builder
	b.WriteString("Активные напоминания (Екб):")
	for _, r := range reminders {
		remLoc := r.RemindAt.In(loc)
		evLoc := r.EventAt.In(loc)
		remFmt := remLoc.Format("02.01 в 15:04")
		if remLoc.Year() != now.Year() {
			remFmt = remLoc.Format("02.01.2006 в 15:04")
		}
		fmt.Fprintf(&b, "\n#%d — %s · напомню %s", r.ID, r.Text, remFmt)
		if evLoc.After(remLoc) {
			evFmt := evLoc.Format("15:04")
			if evLoc.Year() != remLoc.Year() || evLoc.Month() != remLoc.Month() || evLoc.Day() != remLoc.Day() {
				evFmt = evLoc.Format("02.01 в 15:04")
			}
			fmt.Fprintf(&b, " (событие %s)", evFmt)
		}
	}
	b.WriteString("\n\nУдалить: /delreminder <номер>")
	messenger.SendMessage(update.Message.Chat.ID, b.String(), update.Message.ID)
}

// HandleDeleteReminder обрабатывает команду вида "/delreminder 3" или "/delreminder@self 3".
// Возвращает true, если сообщение было этой командой, адресованной этому боту.
func HandleDeleteReminder(update models.Update, messenger *tg.Messenger, db *sql.DB, selfUsername string) bool {
	if update.Message == nil || update.Message.Chat.ID == 0 {
		return false
	}
	cmd, args, ok := parseCommand(update.Message.Text, selfUsername)
	if !ok || cmd != "/delreminder" {
		return false
	}
	if len(args) < 1 {
		messenger.SendMessage(update.Message.Chat.ID, "Укажи номер напоминания, например: /delreminder 1", update.Message.ID)
		return true
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(args[0], "#"), 10, 64)
	if err != nil || id <= 0 {
		messenger.SendMessage(update.Message.Chat.ID, "Номер напоминания должен быть положительным числом.", update.Message.ID)
		return true
	}
	deleted, err := reminder.Delete(db, update.Message.Chat.ID, id)
	if err != nil {
		log.Printf("HandleDeleteReminder: delete #%d failed: %v", id, err)
		messenger.SendMessage(update.Message.Chat.ID, "Не получилось удалить напоминание.", update.Message.ID)
		return true
	}
	if !deleted {
		messenger.SendMessage(update.Message.Chat.ID, fmt.Sprintf("Активное напоминание #%d не найдено.", id), update.Message.ID)
		return true
	}
	messenger.SendMessage(update.Message.Chat.ID, fmt.Sprintf("Напоминание #%d удалено.", id), update.Message.ID)
	return true
}

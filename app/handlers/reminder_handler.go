package handlers

import (
	"database/sql"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/denis1011101/super_cm_bot/app"
	telegram "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

// ShowReminders выводит список активных (ещё не отправленных) напоминаний чата.
func ShowReminders(update models.Update, bot *telegram.Bot, db *sql.DB) {
	if update.Message == nil || update.Message.Chat.ID == 0 {
		return
	}
	reminders, err := app.ListPendingReminders(db, update.Message.Chat.ID)
	if err != nil {
		log.Printf("ShowReminders: failed to list reminders: %v", err)
		app.SendMessage(update.Message.Chat.ID, "Не получилось достать список напоминаний.", bot, update.Message.ID)
		return
	}
	if len(reminders) == 0 {
		app.SendMessage(update.Message.Chat.ID, "Активных напоминаний нет.", bot, update.Message.ID)
		return
	}

	loc := app.ReminderLocation()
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
		b.WriteString(fmt.Sprintf("\n#%d — %s · напомню %s", r.ID, r.Text, remFmt))
		if evLoc.After(remLoc) {
			evFmt := evLoc.Format("15:04")
			if evLoc.Year() != remLoc.Year() || evLoc.Month() != remLoc.Month() || evLoc.Day() != remLoc.Day() {
				evFmt = evLoc.Format("02.01 в 15:04")
			}
			b.WriteString(fmt.Sprintf(" (событие %s)", evFmt))
		}
	}
	b.WriteString("\n\nУдалить: /delreminder <номер>")
	app.SendMessage(update.Message.Chat.ID, b.String(), bot, update.Message.ID)
}

// HandleDeleteReminder обрабатывает команду вида "/delreminder 3" или "/delreminder@bot 3".
// Возвращает true, если сообщение было этой командой.
func HandleDeleteReminder(update models.Update, bot *telegram.Bot, db *sql.DB) bool {
	if update.Message == nil || update.Message.Chat.ID == 0 {
		return false
	}
	fields := strings.Fields(strings.TrimSpace(update.Message.Text))
	if len(fields) == 0 {
		return false
	}
	cmd := strings.ToLower(fields[0])
	if cmd != "/delreminder" && !strings.HasPrefix(cmd, "/delreminder@") {
		return false
	}
	if len(fields) < 2 {
		app.SendMessage(update.Message.Chat.ID, "Укажи номер напоминания, например: /delreminder 1", bot, update.Message.ID)
		return true
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(fields[1], "#"), 10, 64)
	if err != nil || id <= 0 {
		app.SendMessage(update.Message.Chat.ID, "Номер напоминания должен быть положительным числом.", bot, update.Message.ID)
		return true
	}
	deleted, err := app.DeleteReminder(db, update.Message.Chat.ID, id)
	if err != nil {
		log.Printf("HandleDeleteReminder: delete #%d failed: %v", id, err)
		app.SendMessage(update.Message.Chat.ID, "Не получилось удалить напоминание.", bot, update.Message.ID)
		return true
	}
	if !deleted {
		app.SendMessage(update.Message.Chat.ID, fmt.Sprintf("Активное напоминание #%d не найдено.", id), bot, update.Message.ID)
		return true
	}
	app.SendMessage(update.Message.Chat.ID, fmt.Sprintf("Напоминание #%d удалено.", id), bot, update.Message.ID)
	return true
}

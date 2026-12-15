package handlers

import (
	"github.com/denis1011101/super_cm_bot/app"
	telegram "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

// PrivateChatStub — ответ на любое сообщение в личке: бот работает
// только в одном конкретном чате.
const PrivateChatStub = "Эй чел, этот бот работает только в конкретном секретном чате, давай удачи 🍌"

// HandlePrivateMessage отвечает заглушкой на сообщение в личке.
func HandlePrivateMessage(update models.Update, bot *telegram.Bot) {
	message := update.Message
	if message == nil || message.Chat.Type != models.ChatTypePrivate {
		return
	}
	if message.From != nil && message.From.IsBot {
		return
	}
	app.SendMessage(message.Chat.ID, PrivateChatStub, bot, message.ID)
}

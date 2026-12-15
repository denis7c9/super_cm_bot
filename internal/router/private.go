package router

import (
	"github.com/denis1011101/super_cm_bot/internal/tg"
	"github.com/go-telegram/bot/models"
)

// PrivateChatStub — ответ на любое сообщение в личке: бот работает
// только в одном конкретном чате.
const PrivateChatStub = "Эй чел, этот бот работает только в конкретном секретном чате, давай удачи 🍌"

// HandlePrivateMessage отвечает заглушкой на сообщение в личке.
func HandlePrivateMessage(update models.Update, messenger *tg.Messenger) {
	message := update.Message
	if message == nil || message.Chat.Type != models.ChatTypePrivate {
		return
	}
	if message.From != nil && message.From.IsBot {
		return
	}
	messenger.SendMessage(message.Chat.ID, PrivateChatStub, message.ID)
}

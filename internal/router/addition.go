package router

import (
	"log"

	"github.com/denis1011101/super_cm_bot/internal/tg"
	"github.com/go-telegram/bot/models"
)

func HandleBotAddition(update models.Update, messenger *tg.Messenger) {
	bot := messenger.Bot()
	if memberUpdate := update.MyChatMember; memberUpdate != nil && bot != nil {
		if user := tg.MemberUser(memberUpdate.NewChatMember); user != nil && user.ID == bot.ID() {
			switch memberUpdate.Chat.Type {
			case models.ChatTypeGroup, models.ChatTypeSupergroup:
				log.Printf("Bot added to group: %s", memberUpdate.Chat.Title)
				messenger.SendMessage(memberUpdate.Chat.ID, "Здарова! Я ваш новый папочка 😈 Жмякай на кнопку, если не ссылко: /pen", 0)
			case models.ChatTypePrivate:
				log.Printf("Bot added to private chat with: %s", memberUpdate.From.Username)
				messenger.SendMessage(memberUpdate.Chat.ID, "Этот бот работает только в группах.", 0)
			}
		}
	}

	if update.Message != nil && update.Message.GroupChatCreated {
		log.Printf("Создан новый групповой чат: %s", update.Message.Chat.Title)
		messenger.SendMessage(update.Message.Chat.ID, "Привет! Я ваш новый бот. Жмякай на кнопку, если не ссылко: /pen", 0)
	}
}

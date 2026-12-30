package tg

import (
	"context"
	"database/sql"
	"log"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/storage"
	telegram "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

// Messenger отправляет сообщения в Telegram и при наличии memoryDB
// записывает исходящие реплики бота в краткосрочную память Gemini.
type Messenger struct {
	bot      *telegram.Bot
	memoryDB *sql.DB
}

// NewMessenger создаёт Messenger. Если memoryDB == nil, исходящая память не пишется.
func NewMessenger(bot *telegram.Bot, memoryDB *sql.DB) *Messenger {
	return &Messenger{
		bot:      bot,
		memoryDB: memoryDB,
	}
}

// Bot возвращает базовый Telegram-клиент.
func (m *Messenger) Bot() *telegram.Bot {
	if m == nil {
		return nil
	}
	return m.bot
}

// RecordOutgoingMemory сохраняет исходящее сообщение бота в краткосрочную память Gemini.
func (m *Messenger) RecordOutgoingMemory(chatID int64, messageID int, text string) {
	if m == nil || m.memoryDB == nil {
		return
	}
	if err := storage.SaveGeminiBotMessage(m.memoryDB, chatID, messageID, text, time.Now()); err != nil {
		log.Printf("RecordOutgoingMemory: save bot memory error: %v", err)
	}
}

// SendMessage отправляет сообщение в чат или как ответ на конкретное сообщение.
func (m *Messenger) SendMessage(chatID int64, text string, replyToMessageID int) {
	if m == nil || m.bot == nil {
		return
	}
	if messageID, err := SendRaw(chatID, text, m.bot, replyToMessageID); err == nil {
		m.RecordOutgoingMemory(chatID, messageID, text)
	}
}

// SendMessageWithoutMemory отправляет сообщение, не сохраняя его текст в память Gemini.
// Нужно там, где текст пересказывает данные, которые пользователь вправе стереть:
// иначе /forgetme удалит факты, а их копия останется висеть в контексте.
func (m *Messenger) SendMessageWithoutMemory(chatID int64, text string, replyToMessageID int) {
	if m == nil || m.bot == nil {
		return
	}
	if messageID, err := sendRawQuiet(chatID, text, m.bot, replyToMessageID); err == nil && messageID > 0 {
		m.RecordOutgoingMemory(chatID, messageID, "")
	}
}

// SendMessageWithRedactedMemory отправляет полный text в Telegram без логирования
// текста сообщения и сохраняет в краткосрочную память Gemini только обезличенный
// memoryText с привязкой к telegram_message_id (для реакций).
func (m *Messenger) SendMessageWithRedactedMemory(chatID int64, text, memoryText string, replyToMessageID int) {
	if m == nil || m.bot == nil {
		return
	}
	if messageID, err := sendRawQuiet(chatID, text, m.bot, replyToMessageID); err == nil {
		m.RecordOutgoingMemory(chatID, messageID, memoryText)
	}
}

// SendRaw sends a message and returns the Telegram message ID without recording outgoing memory.
func SendRaw(chatID int64, text string, bot *telegram.Bot, replyToMessageID int) (int, error) {
	params := &telegram.SendMessageParams{ChatID: chatID, Text: text}
	if replyToMessageID != 0 {
		params.ReplyParameters = &models.ReplyParameters{MessageID: replyToMessageID}
	}
	sent, err := bot.SendMessage(context.Background(), params)
	if err != nil {
		log.Println("Error sending message:", err)
		return 0, err
	}
	log.Printf("Message sent to chat ID %d: %s", chatID, text)
	return sent.ID, nil
}

func sendRawQuiet(chatID int64, text string, bot *telegram.Bot, replyToMessageID int) (int, error) {
	params := &telegram.SendMessageParams{ChatID: chatID, Text: text}
	if replyToMessageID != 0 {
		params.ReplyParameters = &models.ReplyParameters{MessageID: replyToMessageID}
	}
	sent, err := bot.SendMessage(context.Background(), params)
	if err != nil {
		log.Println("Error sending message:", err)
		return 0, err
	}
	log.Printf("Message sent to chat ID %d (message_id=%d, text redacted)", chatID, sent.ID)
	return sent.ID, nil
}

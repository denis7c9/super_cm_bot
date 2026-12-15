package gemini

import (
	"database/sql"
	"log"
	rand "math/rand/v2"
	"strings"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/storage"
	"github.com/go-telegram/bot/models"
)

func saveGeminiArtifacts(db *sql.DB, chatID int64, author *models.User, userRole, userText, reply string, replyMessageID int, facts []storage.GeminiUserFact, now time.Time) {
	if err := storage.SaveGeminiMemory(db, chatID, tgUserID(author), storage.NormalizeMemoryRole(userRole, "user"), userText, now); err != nil {
		log.Printf("Agent.respond: save user memory error: %v", err)
	}
	if err := storage.SaveGeminiBotMessage(db, chatID, replyMessageID, reply, now); err != nil {
		log.Printf("Agent.respond: save assistant memory error: %v", err)
	}
	for _, fact := range facts {
		userID := storage.ResolveGeminiFactUserID(db, chatID, fact.UserName, author)
		if err := storage.SaveGeminiUserFact(db, chatID, userID, fact.UserName, fact.Fact, now); err != nil {
			log.Printf("Agent.respond: save user fact error: %v", err)
		}
	}
}

// memorySpeakerName — имя, под которым человек виден Gemini в истории чата.
// Это только подпись для промпта: адресуемся к строкам памяти по tg id.
func memorySpeakerName(user *models.User) string {
	if user == nil {
		return "user"
	}
	if name := storage.NormalizeMemoryRole(user.FirstName, ""); name != "" {
		return name
	}
	if name := storage.NormalizeMemoryRole(user.Username, ""); name != "" {
		return name
	}
	return "user"
}

// RecordCommandMemory кладёт в память команду пользователя. Без неё ответ бота
// на /pen или /giga висит в контексте без автора, и непонятно, о ком речь.
func RecordCommandMemory(db *sql.DB, chatID int64, author *models.User, text string) {
	if db == nil {
		return
	}
	if err := storage.SaveGeminiMemory(db, chatID, tgUserID(author), memorySpeakerName(author), text, time.Now()); err != nil {
		log.Printf("RecordCommandMemory: save user memory error: %v", err)
	}
}

// tgUserID — id автора реплики, 0 для самого бота и неизвестных отправителей.
func tgUserID(user *models.User) int64 {
	if user == nil {
		return 0
	}
	return user.ID
}

func maybeLoadGeminiFactsContext(db *sql.DB, chatID int64) (string, error) {
	if db == nil || rand.IntN(2) == 0 { //nolint:gosec
		return "", nil
	}

	limit := 2 + rand.IntN(2) //nolint:gosec
	facts, err := storage.LoadRandomGeminiUserFacts(db, chatID, limit)
	if err != nil {
		return "", err
	}
	if len(facts) == 0 {
		return "", nil
	}

	var b strings.Builder
	for _, fact := range facts {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("- ")
		b.WriteString(fact.UserName)
		b.WriteString(": ")
		b.WriteString(fact.Fact)
	}
	return b.String(), nil
}

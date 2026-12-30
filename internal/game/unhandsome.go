package game

import (
	"database/sql"
	"log"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/holiday"
	"github.com/denis1011101/super_cm_bot/internal/storage"
	"github.com/go-telegram/bot/models"
)

func normalizeUnhandsomeDiffSize(diffSize int) int {
	return min(diffSize, -1)
}

var unhSelection = selectionCommand{name: "/unh", lastUpdate: storage.GetUnhandsomeLastUpdateTime, choose: chooseUnhandsomeReply}

func (s *Service) ChooseUnhandsome(update models.Update) {
	s.runManualSelection(&unhSelection, update, nil)
}

func chooseUnhandsome(db *sql.DB, chatID int64) (string, bool) {
	reply, completed := chooseUnhandsomeReply(db, chatID)
	return reply.text, completed
}

func chooseUnhandsomeReply(db *sql.DB, chatID int64) (gameReply, bool) {
	h := holiday.At(time.Now())

	if SpinSkipAction() {
		if err := storage.UpdateUnhandsomeLastUpdate(db, chatID); err != nil {
			log.Printf("Error updating unhandsome last update: %v", err)
			return gameReply{}, false
		}
		return gameReply{text: skipUnhandsomeMessage(h)}, true
	}

	members, err := storage.GetPenNames(db, chatID)
	if err != nil {
		log.Printf("Error getting pen names: %v", err)
		return gameReply{}, false
	}

	if len(members) <= 1 {
		return gameReply{text: "Недостаточно пенисов в чате 💅"}, false
	}

	randomMember := SelectRandomMember(members)

	pen, err := storage.GetUserPen(db, randomMember.ID, chatID)
	if err != nil {
		if err == sql.ErrNoRows {
			log.Printf("No pen size found for tg_pen_id: %d in chat_id: %d", randomMember.ID, chatID)
		} else {
			log.Printf("Error getting current pen size: %v", err)
		}
		return gameReply{}, false
	}
	log.Printf("Current pen size for tg_pen_id %d in chat_id %d: %d", randomMember.ID, chatID, pen.Size)

	result := SpinDiffPenSize(pen)
	if result.ResultType != "RESET" {
		result.Size = normalizeUnhandsomeDiffSize(result.Size) // гарантируем уменьшение минимум на 1
	}
	newSize := pen.Size + result.Size

	if err := storage.UpdateUnhandsome(db, newSize, randomMember.ID, chatID); err != nil {
		log.Printf("Error updating unhandsome in database: %v", err)
		return gameReply{}, false
	}

	if joke, personal, ok := popGameJoke(db, chatID, randomMember.ID, storage.GameJokeUnh, time.Now()); ok {
		out := gameReply{
			text:     formatUnhCachedReply(randomMember, joke, result, newSize, h),
			personal: personal,
		}
		if personal {
			out.memoryText = formatUnhDepersonalizedMemory(randomMember, result, newSize, h)
		}
		return out, true
	}

	return gameReply{text: randomUnhandsomeMessage(randomMember.Name, result.Size, newSize, h)}, true
}

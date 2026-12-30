package game

import (
	"database/sql"
	"fmt"
	"log"
	"time"

	"github.com/denis7c9/super_cm_bot/internal/holiday"
	"github.com/denis7c9/super_cm_bot/internal/storage"
)

type gameReply struct {
	text       string
	memoryText string
	personal   bool
}

func penJokeCategory(result SpinResult) string {
	switch result.ResultType {
	case "ADD":
		if result.Size <= 2 {
			return storage.GameJokePenAddSmall
		}
		return storage.GameJokePenAddBig
	case "DIFF":
		if result.Size >= -2 {
			return storage.GameJokePenDiffSmall
		}
		return storage.GameJokePenDiffBig
	case "ZERO":
		return storage.GameJokePenZero
	case "RESET":
		return storage.GameJokePenReset
	case "SWAP":
		return storage.GameJokePenSwap
	default:
		return ""
	}
}

func popGameJoke(db *sql.DB, chatID, userID int64, category string, now time.Time) (joke string, personal bool, ok bool) {
	if db == nil || category == "" {
		return "", false, false
	}
	joke, personal, ok, err := storage.PopGameJokeForPlayer(db, chatID, userID, category, now)
	if err != nil {
		log.Printf("popGameJoke: chat=%d user=%d category=%s error: %v", chatID, userID, category, err)
		return "", false, false
	}
	return joke, personal, ok
}

func formatMemberMention(member storage.Member) string {
	if member.Name != "" {
		return "@" + member.Name
	}
	return fmt.Sprintf("игрок %d", member.ID)
}

func holidaySelectionPrefix(h holiday.Holiday) string {
	switch h {
	case holiday.Christmas, holiday.ChristmasEve, holiday.OrthodoxChristmas, holiday.OrthodoxChristmasEve:
		return "🎁 "
	case holiday.NewYear, holiday.NewYearEve, holiday.OldNewYear, holiday.OldNewYearEve:
		return "🎄 "
	case holiday.ChineseNewYear, holiday.ChineseNewYearEve:
		return "🐉 "
	default:
		return ""
	}
}

func formatPenCachedReply(result SpinResult, joke string, partner storage.Member, oldSize, newSize int, h holiday.Holiday) string {
	sizeLabel := h.SizeLabel()
	var responseText string
	switch result.ResultType {
	case "ADD":
		responseText = fmt.Sprintf("+%d см. %s %s: %d см", result.Size, joke, sizeLabel, newSize)
	case "DIFF":
		responseText = fmt.Sprintf("%d см. %s %s: %d см", result.Size, joke, sizeLabel, newSize)
	case "ZERO":
		responseText = fmt.Sprintf("0 см. %s %s: %d см", joke, sizeLabel, newSize)
	case "RESET":
		responseText = fmt.Sprintf("Обнуление! %s %s: %d см", joke, sizeLabel, newSize)
	case "SWAP":
		name := formatMemberMention(partner)
		responseText = fmt.Sprintf("%s %s забирает твои %d см. %s: %d см", joke, name, oldSize, sizeLabel, newSize)
	default:
		responseText = fmt.Sprintf("%s %s: %d см", joke, sizeLabel, newSize)
	}
	if h.IsChristmas() {
		responseText = "🎁 " + responseText
	}
	return responseText
}

func formatPenDepersonalizedMemory(result SpinResult, partner storage.Member, oldSize, newSize int, h holiday.Holiday) string {
	sizeLabel := h.SizeLabel()
	var responseText string
	switch result.ResultType {
	case "ADD":
		responseText = fmt.Sprintf("+%d см. %s: %d см", result.Size, sizeLabel, newSize)
	case "DIFF":
		responseText = fmt.Sprintf("%d см. %s: %d см", result.Size, sizeLabel, newSize)
	case "ZERO":
		responseText = fmt.Sprintf("0 см. %s: %d см", sizeLabel, newSize)
	case "RESET":
		responseText = fmt.Sprintf("Обнуление! %s: %d см", sizeLabel, newSize)
	case "SWAP":
		name := formatMemberMention(partner)
		responseText = fmt.Sprintf("Обмен: %s забирает твои %d см. %s: %d см", name, oldSize, sizeLabel, newSize)
	default:
		responseText = fmt.Sprintf("%s: %d см", sizeLabel, newSize)
	}
	if h.IsChristmas() {
		responseText = "🎁 " + responseText
	}
	return responseText
}

func formatGigaCachedReply(member storage.Member, joke string, addSize, newSize int, h holiday.Holiday) string {
	return fmt.Sprintf(
		"%sГигачад дня — %s! %s +%d см. Теперь %d см.",
		holidaySelectionPrefix(h),
		formatMemberMention(member),
		joke,
		addSize,
		newSize,
	)
}

func formatGigaDepersonalizedMemory(member storage.Member, addSize, newSize int, h holiday.Holiday) string {
	return fmt.Sprintf(
		"%sГигачад дня — %s! +%d см. Теперь %d см.",
		holidaySelectionPrefix(h),
		formatMemberMention(member),
		addSize,
		newSize,
	)
}

func formatUnhCachedReply(member storage.Member, joke string, result SpinResult, newSize int, h holiday.Holiday) string {
	if result.ResultType == "RESET" {
		return fmt.Sprintf(
			"%sПидор дня — %s! %s Обнуление (%d см). Теперь %d см.",
			holidaySelectionPrefix(h),
			formatMemberMention(member),
			joke,
			result.Size,
			newSize,
		)
	}
	return fmt.Sprintf(
		"%sПидор дня — %s! %s %d см. Теперь %d см.",
		holidaySelectionPrefix(h),
		formatMemberMention(member),
		joke,
		result.Size,
		newSize,
	)
}

func formatUnhDepersonalizedMemory(member storage.Member, result SpinResult, newSize int, h holiday.Holiday) string {
	if result.ResultType == "RESET" {
		return fmt.Sprintf(
			"%sПидор дня — %s! Обнуление (%d см). Теперь %d см.",
			holidaySelectionPrefix(h),
			formatMemberMention(member),
			result.Size,
			newSize,
		)
	}
	return fmt.Sprintf(
		"%sПидор дня — %s! %d см. Теперь %d см.",
		holidaySelectionPrefix(h),
		formatMemberMention(member),
		result.Size,
		newSize,
	)
}

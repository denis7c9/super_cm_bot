package game

import (
	"database/sql"
	"fmt"
	"log"
	"math/rand"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/holiday"
	"github.com/denis1011101/super_cm_bot/internal/storage"
	"github.com/go-telegram/bot/models"
)

// Шаблоны ответа на обмен. Аргументы: имя партнёра, прежняя длина, подпись, новая длина.
var swapReplies = []string{
	"Вас с %s перепутали в роддоме 👶 Твои %d см теперь у него. %s: %d см",
	"Обмен без возврата 🤝 %s теперь носит твои %d см. %s: %d см",
	"Поменялись членами, как пацаны наклейками из жвачки 🃏 %s забирает твои %d см. %s: %d см",
}

// HandleSpin обрабатывает команду /pen.
func (s *Service) HandleSpin(update models.Update) {
	userID := update.Message.From.ID
	chatID := update.Message.Chat.ID

	exists, err := storage.UserExists(s.db, userID, chatID)
	if err != nil {
		log.Printf("Error checking if user exists: %v", err)
		return
	}

	if !exists {
		log.Printf("User not found in database, registering: %v", userID)
		s.registerMember(update, true)
	}

	reply, err := s.spinPenReply(userID, chatID, holiday.At(time.Now()), SpinPenSize)
	if err != nil {
		log.Printf("Error spinning pen: %v", err)
		return
	}
	if reply.text == "" {
		s.messenger.SendMessage(chatID, "Могу только по губам поводить. Приходи позже...", update.Message.ID)
		return
	}
	if reply.personal {
		log.Printf("Response text: [redacted personal joke] chat=%d user=%d", chatID, userID)
		s.messenger.SendMessageWithRedactedMemory(chatID, reply.text, reply.memoryText, update.Message.ID)
		return
	}
	log.Printf("Response text: %s", reply.text)
	s.messenger.SendMessage(chatID, reply.text, update.Message.ID)
}

// EnsureRegistered регистрирует участников, пишущих в чат.
func (s *Service) EnsureRegistered(update models.Update) {
	userID := update.Message.From.ID
	chatID := update.Message.Chat.ID

	exists, err := storage.UserExists(s.db, userID, chatID)
	if err != nil {
		log.Printf("Error checking if user exists: %v", err)
		return
	}

	if !exists && (!isUserLeaveEvent(update) || isUserJoinEvent(update)) {
		log.Printf("User not found in database, registering: %v", userID)
		s.registerMember(update, true)
	}

	pen, err := storage.GetUserPen(s.db, userID, chatID)
	if err != nil {
		log.Printf("Error querying pen size: %v", err)
		return
	}

	log.Printf("Current pen size for tg_pen_id %d in chat_id %d: %d", userID, chatID, pen.Size)
}

func (s *Service) spinPen(userID, chatID int64, h holiday.Holiday, spin func(storage.Pen) SpinResult) (string, error) {
	reply, err := s.spinPenReply(userID, chatID, h, spin)
	return reply.text, err
}

func (s *Service) spinPenReply(userID, chatID int64, h holiday.Holiday, spin func(storage.Pen) SpinResult) (gameReply, error) {
	// /giga и /unh тоже меняют размеры. Не даём им затереть результат обмена.
	s.mu.Lock()
	defer s.mu.Unlock()

	pen, err := storage.GetUserPen(s.db, userID, chatID)
	if err != nil {
		return gameReply{}, err
	}
	if s.checkIsSpinNotLegal(pen.LastUpdateTime) {
		return gameReply{}, nil
	}

	result := spin(pen)
	var partner storage.Member
	var newSize int
	if result.ResultType == "SWAP" {
		partner, newSize, err = storage.SwapUserPen(s.db, userID, chatID, pen.Size)
		if err == sql.ErrNoRows {
			result = SpinRegularPenSize()
		} else if err != nil {
			return gameReply{}, err
		}
	}
	if result.ResultType != "SWAP" {
		if result.ResultType != "RESET" {
			result.Size *= h.SpinMultiplier()
		}
		newSize = pen.Size + result.Size
		if err := storage.UpdateUserPen(s.db, userID, chatID, newSize); err != nil {
			return gameReply{}, err
		}
	}
	log.Printf("Spin result for %d in chat %d: %+v", userID, chatID, result)
	log.Printf("Updated pen size: %d", newSize)

	if joke, personal, ok := popGameJoke(s.db, chatID, userID, penJokeCategory(result), time.Now()); ok {
		out := gameReply{
			text:     formatPenCachedReply(result, joke, partner, pen.Size, newSize, h),
			personal: personal,
		}
		if personal {
			out.memoryText = formatPenDepersonalizedMemory(result, partner, pen.Size, newSize, h)
		}
		return out, nil
	}

	sizeLabel := h.SizeLabel()

	var responseText string
	switch result.ResultType {
	case "ADD":
		switch result.Size {
		case 1:
			responseText = fmt.Sprintf("+1 и все. %s: %d см", sizeLabel, newSize)
		case 2:
			responseText = fmt.Sprintf("+2 это уже лучше чем +1 🤡 %s: %d см", sizeLabel, newSize)
		case 3:
			responseText = fmt.Sprintf("+3 на повышение идешь?🍆 %s: %d см", sizeLabel, newSize)
		case 4:
			responseText = fmt.Sprintf("+4 воу чел! Я смотрю ты подходишь к делу серьезно 😎 %s: %d см", sizeLabel, newSize)
		case 5:
			responseText = fmt.Sprintf("Это RAMPAGE🔥 +5 АУФ волчара 🐺 %s: %d см", sizeLabel, newSize)
		default:
			responseText = fmt.Sprintf("+%d это охуенно! %s: %d см", result.Size, sizeLabel, newSize)
		}
	case "DIFF":
		switch result.Size {
		case -1:
			responseText = fmt.Sprintf("-1 ты чё, пидр? Да я шучу. %s: %d см", sizeLabel, newSize)
		case -2:
			responseText = fmt.Sprintf("-2 не велика потеря, бро 🥸 %s: %d см", sizeLabel, newSize)
		case -3:
			responseText = fmt.Sprintf("-3 это хуже чем +1 🤡 %s: %d см", sizeLabel, newSize)
		case -4:
			responseText = fmt.Sprintf("-4 не переживай, до свадьбы отрастет 🤥 %s: %d см", sizeLabel, newSize)
		case -5:
			responseText = fmt.Sprintf("У тебя -5, петушара🐓 И я не шучу. %s: %d см", sizeLabel, newSize)
		default:
			responseText = fmt.Sprintf("%d — серьёзный удар, но ты всё ещё в игре. %s: %d см", result.Size, sizeLabel, newSize)
		}
	case "SWAP":
		name := "@" + partner.Name
		if partner.Name == "" {
			name = fmt.Sprintf("игрок %d", partner.ID)
		}
		responseText = fmt.Sprintf(swapReplies[rand.Intn(len(swapReplies))], name, pen.Size, sizeLabel, newSize)
	case "RESET":
		responseText = fmt.Sprintf("Теперь ты просто пезда. %s: %d см", sizeLabel, newSize)
	case "ZERO":
		responseText = fmt.Sprintf("Чеееел... у тебя 0 см прибавилось. %s: %d см", sizeLabel, newSize)
	}
	if h.IsChristmas() {
		responseText = "🎁 " + responseText
	}

	return gameReply{text: responseText}, nil
}

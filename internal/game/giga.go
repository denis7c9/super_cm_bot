package game

import (
	"crypto/rand"
	"database/sql"
	"fmt"
	"log"
	"math/big"
	mathrand "math/rand"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/holiday"
	"github.com/denis1011101/super_cm_bot/internal/storage"
	"github.com/go-telegram/bot/models"
)

// averagePenMass возвращает массу среднестатистического европейского в граммах (130..140).
func averagePenMass() (int, error) {
	nBig, err := rand.Int(rand.Reader, big.NewInt(11)) // 0..10
	if err != nil {
		return 0, err
	}
	return int(nBig.Int64()) + 130, nil // 130..140
}

// kineticEnergy вычисляет кинетическую энергию.
func kineticEnergy(velocity int) (int, error) {
	mass, err := averagePenMass()
	if err != nil {
		return 0, err
	}
	return int(0.5 * float64(mass) * float64(velocity*velocity)), nil
}

// potentialEnergy вычисляет потенциальную энергию.
func potentialEnergy(height int) (int, error) {
	mass, err := averagePenMass()
	if err != nil {
		return 0, err
	}
	const g = 9.81
	return int(float64(mass) * g * float64(height)), nil
}

// averageVoltage возвращает напряжение в милливольтах (1..100).
func averageVoltage() (int, error) {
	nBig, err := rand.Int(rand.Reader, big.NewInt(100)) // 0..99
	if err != nil {
		return 0, err
	}
	return int(nBig.Int64()) + 1, nil // 1..100
}

// ohmLaw вычисляет ток по закону Ома.
func ohmLaw(resistance int) (int, error) {
	voltage, err := averageVoltage()
	if err != nil {
		return 0, err
	}
	if resistance == 0 {
		return 0, fmt.Errorf("resistance can't be zero")
	}
	return voltage / resistance, nil
}

func normalizeGigaAddSize(addSize int) int {
	addSize = min(addSize, 15)
	addSize = max(addSize, 1)
	return addSize
}

var gigaSelection = selectionCommand{name: "/giga", lastUpdate: storage.GetGigaLastUpdateTime, choose: chooseGigaReply}

func (s *Service) ChooseGiga(update models.Update) {
	s.runManualSelection(&gigaSelection, update, nil)
}

func chooseGiga(db *sql.DB, chatID int64) (string, bool) {
	reply, completed := chooseGigaReply(db, chatID)
	return reply.text, completed
}

func chooseGigaReply(db *sql.DB, chatID int64) (gameReply, bool) {
	h := holiday.At(time.Now())

	if SpinSkipAction() {
		if err := storage.UpdateGigaLastUpdate(db, chatID); err != nil {
			log.Printf("Error updating giga last update: %v", err)
			return gameReply{}, false
		}
		return gameReply{text: skipGigaMessage(h)}, true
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

	result := SpinAddPenSize(pen)

	// Выбираем случайную формулу: 0 - kinetic, 1 - potential, 2 - ohm
	formula := mathrand.Intn(3)
	var addSize int
	var formulaName string
	switch formula {
	case 0:
		velocity := result.Size % 6
		raw, err := kineticEnergy(velocity)
		if err != nil {
			log.Printf("Ошибка расчёта kineticEnergy: %v", err)
			addSize = 0
		} else {
			addSize = raw / 70
		}
		formulaName = "kineticEnergy"
	case 1:
		height := result.Size % 6
		raw, err := potentialEnergy(height)
		if err != nil {
			log.Printf("Ошибка расчёта potentialEnergy: %v", err)
			addSize = 0
		} else {
			addSize = raw / 330
		}
		formulaName = "potentialEnergy"
	case 2:
		resistance := result.Size % 6
		if resistance == 0 {
			resistance = 1
		}
		raw, err := ohmLaw(resistance)
		if err != nil {
			log.Printf("Ошибка расчёта ohmLaw: %v", err)
			addSize = 0
		} else {
			addSize = raw / 2
		}
		formulaName = "ohmLaw"
	}

	addSize = normalizeGigaAddSize(addSize)

	if multiplier := h.SpinMultiplier(); multiplier > 1 {
		addSize *= multiplier
		log.Printf("Holiday multiplier applied to /giga: x%d", multiplier)
	}

	log.Printf("Calculated addSize: %d (formula #%d: %s)", addSize, formula, formulaName)

	newSize := pen.Size + addSize

	if err := storage.UpdateGiga(db, newSize, randomMember.ID, chatID); err != nil {
		log.Printf("Error updating giga in database: %v", err)
		return gameReply{}, false
	}

	if joke, personal, ok := popGameJoke(db, chatID, randomMember.ID, storage.GameJokeGiga, time.Now()); ok {
		out := gameReply{
			text:     formatGigaCachedReply(randomMember, joke, addSize, newSize, h),
			personal: personal,
		}
		if personal {
			out.memoryText = formatGigaDepersonalizedMemory(randomMember, addSize, newSize, h)
		}
		return out, true
	}

	return gameReply{text: randomGigaMessage(randomMember.Name, addSize, newSize, h)}, true
}

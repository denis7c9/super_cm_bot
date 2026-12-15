package game

import (
	"log"
	"math/rand"

	"github.com/denis1011101/super_cm_bot/internal/storage"
)

type SpinResult struct {
	ResultType string
	Size       int
}

const (
	maxRoll    = 10_000_000
	resetRange = 100_000
	swapRange  = resetRange * 9 / 10
)

func SpinPenSize(pen storage.Pen) SpinResult {
	return spinWithRoll(pen, rollForPen(pen), false)
}

func SpinAddPenSize(_ storage.Pen) SpinResult {
	return calculateResult(true, false)
}

func SpinDiffPenSize(pen storage.Pen) SpinResult {
	return spinWithRoll(pen, rollForPen(pen), true)
}

func rollForPen(pen storage.Pen) int {
	if pen.Size >= 1000 {
		return maxRoll
	}
	lower := pen.Size * 10_000
	return lower + rand.Intn(maxRoll-lower+1)
}

// Один бросок сохраняет прежний шанс обнуления. Обмен доступен только в /pen.
func spinWithRoll(pen storage.Pen, roll int, diffOnly bool) SpinResult {
	switch {
	case roll > maxRoll-resetRange:
		return SpinResult{ResultType: "RESET", Size: -pen.Size}
	case !diffOnly && roll > maxRoll-resetRange-swapRange:
		return SpinResult{ResultType: "SWAP"}
	default:
		return calculateResult(false, diffOnly)
	}
}

// SpinRegularPenSize используется, когда в чате не с кем меняться.
func SpinRegularPenSize() SpinResult {
	return calculateResult(false, false)
}

func calculateResult(needAdd bool, needDiff bool) SpinResult {
	minVal := -10000000
	if needAdd {
		minVal = 0
	}
	maxVal := 50000000
	if needDiff {
		maxVal = 0
	}

	randomInt := rand.Intn(maxVal-minVal+1) + minVal
	log.Printf("Random integer generated: %d", randomInt)

	if randomInt > 40000000 {
		randomInt -= 40000000
	}
	if randomInt > 30000000 {
		randomInt -= 30000000
	}
	if randomInt > 20000000 {
		randomInt -= 20000000
	}
	if randomInt > 10000000 {
		randomInt -= 10000000
	}

	multiplicator := 1
	if randomInt < 0 {
		multiplicator = -1
	}

	size := calculateRandSize(randomInt * multiplicator)
	log.Printf("Calculated size: %d", size)

	if size > 0 {
		size *= multiplicator
	}

	switch {
	case size < 0:
		log.Printf("Result type: DIFF, size: %d", size)
		return SpinResult{ResultType: "DIFF", Size: size}
	case size == 0:
		log.Printf("Result type: ZERO, size: %d", size)
		return SpinResult{ResultType: "ZERO", Size: size}
	default:
		log.Printf("Result type: ADD, size: %d", size)
		return SpinResult{ResultType: "ADD", Size: size}
	}
}

func calculateRandSize(randomInt int) int {
	log.Printf("calculateRandSize called with randomInt: %d", randomInt)
	var size int
	switch {
	case randomInt > 500000 && randomInt <= 4000000:
		size = 1
	case randomInt > 4000000 && randomInt <= 6500000:
		size = 2
	case randomInt > 6500000 && randomInt <= 8000000:
		size = 3
	case randomInt > 8000000 && randomInt <= 9500000:
		size = 4
	case randomInt > 9500000 && randomInt <= 10000000:
		size = 5
	default:
		size = 0
	}
	log.Printf("Calculated size: %d", size)
	return size
}

// SelectRandomMember выбирает случайного участника из списка.
func SelectRandomMember(members []storage.Member) storage.Member {
	if len(members) == 0 {
		return storage.Member{}
	}
	randomInt := rand.Intn((len(members) * 1000000) - 1)
	selectedMember := members[randomInt/1000000]
	log.Printf("Selected member: %+v", selectedMember)
	return selectedMember
}

// SpinSkipAction возвращает true, если действие должно быть пропущено (1% шанс).
func SpinSkipAction() bool {
	randomInt := rand.Intn(100)
	return randomInt > 98
}

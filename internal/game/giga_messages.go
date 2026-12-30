package game

import (
	"fmt"
	"math/rand"
	"strings"

	"github.com/denis7c9/super_cm_bot/internal/holiday"
)

func firstGigaSetHoliday(username string, diffSize int, newSize int) string {
	messages := []string{
		"Жи есть! Сэйчас поищем новогоднего кразавчика ☝️",
		"Эу! У кого камри 3.5? 🏎",
		"Может хотябы приора есть? 🚗",
		"Похуй. Сэйчас у пацанов поспрашиваю кто? что? как? 🤷‍♂️",
		fmt.Sprintf("Воу воу воу паприветсвуйте новогоднего хасанчика @%s!🔥 Твой хуй стал длиннее на %d см Теперь он %d см.", username, diffSize, newSize),
	}
	return strings.Join(messages, "\n")
}

func secondGigaSetHoliday(username string, diffSize int, newSize int) string {
	messages := []string{
		"Хочешь узнать кто сегодня новогодний альфа самец? 🤨",
		"Этот в цирке выступает... 🎪",
		"Тот запомнить не может. Тупой ссука.",
		"А у этого хуя даже нет 🔫",
		fmt.Sprintf("А вот и он наш волчара новогодний альфа самец @%s! 🐺🔥 Твой хуй стал длиннее на %d см. Теперь он %d см.", username, diffSize, newSize),
	}
	return strings.Join(messages, "\n")
}

func thirdGigaSetHoliday(username string, diffSize int, newSize int) string {
	messages := []string{
		"Хмм... Кто же сегодня новогодний гигачад?🎄",
		"Провожу фотосессию 📸",
		"Обрабатываю снимки 📀",
		"Анализирую фотографии 🔬",
		"Синтезирую ДНК 🧬",
		fmt.Sprintf("@%s бля реально новогодний гигачад. 🎅 Твой хуй стал длиннее на %d см. Теперь он %d см.", username, diffSize, newSize),
	}
	return strings.Join(messages, "\n")
}

func firstGigaSet(username string, diffSize int, newSize int) string {
	messages := []string{
		"Жи есть! Сэйчас поищем кразавчика ☝️",
		"Эу! У кого камри 3.5? 🏎",
		"Может хотябы приора есть? 🚗",
		"Похуй. Сэйчас у пацанов поспрашиваю кто? что? как? 🤷‍♂️",
		fmt.Sprintf("Воу воу воу паприветсвуйте хасанчика @%s!🔥 Твой хуй стал длиннее на %d см Теперь он %d см.", username, diffSize, newSize),
	}
	return strings.Join(messages, "\n")
}

func secondGigaSet(username string, diffSize int, newSize int) string {
	messages := []string{
		"Хочешь узнать кто сегодня альфа самец? 🤨",
		"Этот в цирке выступает... 🎪",
		"Тот запомнить не может. Тупой ссука.",
		"А у этого хуя даже нет 🔫",
		fmt.Sprintf("А вот и он наш волчара альфа самец @%s! 🐺🔥 Твой хуй стал длиннее на %d см. Теперь он %d см.", username, diffSize, newSize),
	}
	return strings.Join(messages, "\n")
}

func thirdGigaSet(username string, diffSize int, newSize int) string {
	messages := []string{
		"Хмм... Кто же сегодня гигачад?",
		"Провожу фотосессию 📸",
		"Обрабатываю снимки 📀",
		"Анализирую фотографии 🔬",
		"Синтезирую ДНК 🧬",
		fmt.Sprintf("@%s бля реально гигачад. Твой хуй стал длиннее на %d см. Теперь он %d см.", username, diffSize, newSize),
	}
	return strings.Join(messages, "\n")
}

var gigaMessageSets = []func(username string, diffSize int, newSize int) string{
	firstGigaSet,
	secondGigaSet,
	thirdGigaSet,
}

var gigaMessageSetsHoliday = []func(username string, diffSize int, newSize int) string{
	firstGigaSetHoliday,
	secondGigaSetHoliday,
	thirdGigaSetHoliday,
}

func randomGigaMessage(username string, diffSize int, newSize int, h holiday.Holiday) string {
	messageSets := gigaMessageSets
	switch h {
	case holiday.Christmas, holiday.ChristmasEve, holiday.OrthodoxChristmas, holiday.OrthodoxChristmasEve:
		return fmt.Sprintf("🔔 Колокольчики прозвенели, рождественский гигачад найден!\n🎁 @%s, тебе выпало +%d см. Теперь у тебя %d см.", username, diffSize, newSize)
	case holiday.NewYear, holiday.NewYearEve, holiday.OldNewYear, holiday.OldNewYearEve:
		messageSets = gigaMessageSetsHoliday
	case holiday.ChineseNewYear, holiday.ChineseNewYearEve:
		return fmt.Sprintf("🐉 Дракон проснулся, китайский гигачад найден!\n🧧 @%s, тебе выпало +%d см. Теперь у тебя %d см.", username, diffSize, newSize)
	}
	spin := rand.Intn(len(messageSets))
	return messageSets[spin](username, diffSize, newSize)
}

func skipGigaMessage(h holiday.Holiday) string {
	if h.IsChristmas() {
		return "🎅 Санта забрал мешок с сантиметрами. Сегодня обойдёмся без гигачада. " + h.Greeting()
	}
	text := "Я блять тут альфа! +10 000 к моему хую! Так что пошли нахуй 👿"
	if greeting := h.Greeting(); greeting != "" {
		text += " " + greeting
	}
	return text
}

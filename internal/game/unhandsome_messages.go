package game

import (
	"fmt"
	"math/rand"
	"strings"

	"github.com/denis7c9/super_cm_bot/internal/holiday"
)

func firstUnhandsomeSetHoliday(username string, diffSize int, newSize int) string {
	messages := []string{
		"Разворачиваю сервис по поиску новогодних пидорасов ✈️",
		"ping global.pidoras.com...",
		"pong 64 bytes from \"zaebal pingovat\"...",
		"Делаю запрос на поиск 🔎",
		"О, что-то нашлось...",
		fmt.Sprintf("Ага, новогодний пидор дня @%s! Твой хуй стал короче на %d см. Теперь он %d см.", username, diffSize, newSize),
	}
	return strings.Join(messages, "\n")
}

func secondUnhandsomeSetHoliday(username string, diffSize int, newSize int) string {
	messages := []string{
		"Начинаю расследование️ 🕵️‍♂️",
		"Отправляю запрос в антипидорскую службу 📩",
		"Уточняю координаты объекта 📍",
		"Избавляюсь от свидетелей 🥷",
		fmt.Sprintf("Попался, новогодний пидор. Мой попу, @%s. Твой хуй стал короче на %d см. Теперь он %d см.", username, diffSize, newSize),
	}
	return strings.Join(messages, "\n")
}

func thirdUnhandsomeSetHoliday(username string, diffSize int, newSize int) string {
	messages := []string{
		"Сча поищу.",
		"Первым делом зайду в бар 🍺",
		"Теперь погнал в клуб 🎉",
		"Ооо тут ещё казино есть 🎰",
		"Ёбаный рот этого казино... А? Что? Пидора надо найти? Сча.",
		fmt.Sprintf("Пусть новогодним пидором будет @%s. Твой хуй стал короче на %d см. Теперь он %d см.", username, diffSize, newSize),
	}
	return strings.Join(messages, "\n")
}

func firstUnhandsomeSet(username string, diffSize int, newSize int) string {
	messages := []string{
		"Разворачиваю сервис по поиску пидорасов ✈️",
		"ping global.pidoras.com...",
		"pong 64 bytes from \"zaebal pingovat\"...",
		"Делаю запрос на поиск 🔎",
		"О, что-то нашлось...",
		fmt.Sprintf("Ага, пидор дня @%s! Твой хуй стал короче на %d см. Теперь он %d см.", username, diffSize, newSize),
	}
	return strings.Join(messages, "\n")
}

func secondUnhandsomeSet(username string, diffSize int, newSize int) string {
	messages := []string{
		"Начинаю расследование️ 🕵️‍♂️",
		"Отправляю запрос в антипидорскую службу 📩",
		"Уточняю координаты объекта 📍",
		"Избавляюсь от свидетелей 🥷",
		fmt.Sprintf("Попался, пидор. Мой попу, @%s. Твой хуй стал короче на %d см. Теперь он %d см.", username, diffSize, newSize),
	}
	return strings.Join(messages, "\n")
}

func thirdUnhandsomeSet(username string, diffSize int, newSize int) string {
	messages := []string{
		"Сча поищу.",
		"Первым делом зайду в бар 🍺",
		"Теперь погнал в клуб 🎉",
		"Ооо тут ещё казино есть 🎰",
		"Ёбаный рот этого казино... А? Что? Пидора надо найти? Сча.",
		fmt.Sprintf("Пусть пидором будет @%s. Твой хуй стал короче на %d см. Теперь он %d см.", username, diffSize, newSize),
	}
	return strings.Join(messages, "\n")
}

var unhandsomeMessageSets = []func(username string, diffSize int, newSize int) string{
	firstUnhandsomeSet,
	secondUnhandsomeSet,
	thirdUnhandsomeSet,
}

var unhandsomeMessageSetsHoliday = []func(username string, diffSize int, newSize int) string{
	firstUnhandsomeSetHoliday,
	secondUnhandsomeSetHoliday,
	thirdUnhandsomeSetHoliday,
}

func randomUnhandsomeMessage(username string, diffSize int, newSize int, h holiday.Holiday) string {
	messageSets := unhandsomeMessageSets
	switch h {
	case holiday.Christmas, holiday.ChristmasEve, holiday.OrthodoxChristmas, holiday.OrthodoxChristmasEve:
		return fmt.Sprintf("🎅 Санта внёс @%s в список непристойных пидоров. Твой хуй стал короче на %d см. Теперь он %d см.", username, diffSize, newSize)
	case holiday.NewYear, holiday.NewYearEve, holiday.OldNewYear, holiday.OldNewYearEve:
		messageSets = unhandsomeMessageSetsHoliday
	case holiday.ChineseNewYear, holiday.ChineseNewYearEve:
		return fmt.Sprintf("🐉 Дракон выбрал жертву: пидор дня @%s. Твой хуй стал короче на %d см. Теперь он %d см. 🧧", username, diffSize, newSize)
	}
	spin := rand.Intn(len(messageSets))
	return messageSets[spin](username, diffSize, newSize)
}

func skipUnhandsomeMessage(h holiday.Holiday) string {
	messages := []string{
		"Бляяя опять работать...",
		"Ну давай посмотрим, что у нас тут есть.",
		"Иди нахуй, сегодня все пидоры.",
	}
	if greeting := h.Greeting(); greeting != "" {
		messages[len(messages)-1] += " " + greeting
	}
	return strings.Join(messages, "\n")
}

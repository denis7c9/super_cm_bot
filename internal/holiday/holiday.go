package holiday

import (
	"math/rand"
	"time"
)

type Holiday int

const (
	None Holiday = iota
	Christmas
	OrthodoxChristmas
	NewYear
	OldNewYear
	ChineseNewYear
)

// Границы праздников:
//   - Рождество: 24–25 декабря.
//   - Православное Рождество: 6–7 января (сочельник и сам праздник).
//   - Новый год: 31 декабря – 10 января (новогодние каникулы в РФ), кроме православного Рождества.
//   - Старый Новый год: 13–14 января.
//   - Китайский Новый год: канун, сам праздник и ещё 6 дней (8 дней, как в КНР).
const (
	chineseNewYearDaysBefore = 1
	chineseNewYearDaysAfter  = 6
)

// ChineseNewYearReminderDay — за неделю до самой ранней возможной даты
// китайского Нового года (21 января).
const ChineseNewYearReminderDay = 14

// Китайский Новый год привязан к лунному календарю, поэтому даты заданы вручную.
// Когда они закончатся, бот напомнит в чате добавить следующий год.
var chineseNewYearDates = map[int]time.Time{
	2026: time.Date(2026, time.February, 17, 0, 0, 0, 0, time.UTC),
	2027: time.Date(2027, time.February, 6, 0, 0, 0, 0, time.UTC),
	2028: time.Date(2028, time.January, 26, 0, 0, 0, 0, time.UTC),
	2029: time.Date(2029, time.February, 13, 0, 0, 0, 0, time.UTC),
	2030: time.Date(2030, time.February, 3, 0, 0, 0, 0, time.UTC),
}

// ChineseNewYearDate возвращает дату китайского Нового года, если она задана.
func ChineseNewYearDate(year int) (time.Time, bool) {
	date, ok := chineseNewYearDates[year]
	return date, ok
}

// At возвращает праздник, действующий в указанный момент времени.
func At(now time.Time) Holiday {
	year, month, day := now.Date()
	monthDay := int(month)*100 + day
	switch {
	case month == time.December && (day == 24 || day == 25):
		return Christmas
	case month == time.January && (day == 6 || day == 7):
		return OrthodoxChristmas
	case monthDay >= 1231 || monthDay <= 110:
		return NewYear
	case monthDay == 113 || monthDay == 114:
		return OldNewYear
	}

	if date, ok := ChineseNewYearDate(year); ok {
		today := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
		from := date.AddDate(0, 0, -chineseNewYearDaysBefore)
		to := date.AddDate(0, 0, chineseNewYearDaysAfter)
		if !today.Before(from) && !today.After(to) {
			return ChineseNewYear
		}
	}
	return None
}

func (h Holiday) SpinMultiplier() int {
	if h != None && rand.Intn(3) != 0 {
		return rand.Intn(5) + 1
	}
	return 1
}

// IsChristmas — любое из двух Рождеств, у них общие праздничные тексты.
func (h Holiday) IsChristmas() bool {
	return h == Christmas || h == OrthodoxChristmas
}

// SizeLabel — подпись длины в ответе на /pen.
func (h Holiday) SizeLabel() string {
	switch h {
	case Christmas:
		return "Твой рождественский сайз"
	case OrthodoxChristmas:
		return "Твой православный рождественский сайз"
	case NewYear:
		return "Твой новогодний сайз"
	case OldNewYear:
		return "Твой старо-новогодний сайз"
	case ChineseNewYear:
		return "Твой драконий сайз"
	}
	return "Твой сайз"
}

// Greeting — короткое поздравление для сообщений о пропуске выбора.
func (h Holiday) Greeting() string {
	switch h {
	case Christmas, OrthodoxChristmas:
		return "С Рождеством!"
	case NewYear:
		return "С новым годом!"
	case OldNewYear:
		return "Со старым Новым годом!"
	case ChineseNewYear:
		return "С китайским Новым годом! 🏮"
	}
	return ""
}

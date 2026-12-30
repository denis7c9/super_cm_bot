package holiday

import (
	"math/rand"
	"sync"
	"time"
)

const TimezoneName = "Asia/Yekaterinburg"

var (
	locationOnce sync.Once
	location     *time.Location
)

// Location возвращает часовой пояс Asia/Yekaterinburg (UTC+5).
func Location() *time.Location {
	locationOnce.Do(func() {
		loc, err := time.LoadLocation(TimezoneName)
		if err != nil {
			loc = time.FixedZone(TimezoneName, 5*3600)
		}
		location = loc
	})
	return location
}

type Holiday int

const (
	None Holiday = iota
	Christmas
	ChristmasEve
	OrthodoxChristmas
	OrthodoxChristmasEve
	NewYear
	NewYearEve
	OldNewYear
	OldNewYearEve
	ChineseNewYear
	ChineseNewYearEve
)

// Границы праздников (по времени Asia/Yekaterinburg):
//   - Рождество: 24 декабря (канун) и 25 декабря (сам праздник).
//   - Православное Рождество: 6 января (сочельник/канун) и 7 января (сам праздник).
//   - Новый год: 31 декабря (канун) и 1–10 января (новогодние каникулы в РФ), кроме православного Рождества.
//   - Старый Новый год: 13 января (канун) и 14 января (сам праздник).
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

// At возвращает праздник, действующий в указанный момент времени по Екатеринбургу.
func At(now time.Time) Holiday {
	local := now.In(Location())
	year, month, day := local.Date()
	monthDay := int(month)*100 + day
	switch {
	case month == time.December && day == 24:
		return ChristmasEve
	case month == time.December && day == 25:
		return Christmas
	case month == time.January && day == 6:
		return OrthodoxChristmasEve
	case month == time.January && day == 7:
		return OrthodoxChristmas
	case monthDay == 1231:
		return NewYearEve
	case monthDay <= 110:
		return NewYear
	case monthDay == 113:
		return OldNewYearEve
	case monthDay == 114:
		return OldNewYear
	}

	if date, ok := ChineseNewYearDate(year); ok {
		today := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
		from := date.AddDate(0, 0, -chineseNewYearDaysBefore)
		to := date.AddDate(0, 0, chineseNewYearDaysAfter)
		if !today.Before(from) && !today.After(to) {
			if today.Before(date) {
				return ChineseNewYearEve
			}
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

// IsChristmas — любое из двух Рождеств (включая канун), у них общие праздничные тексты.
func (h Holiday) IsChristmas() bool {
	return h == Christmas || h == ChristmasEve || h == OrthodoxChristmas || h == OrthodoxChristmasEve
}

// IsEve сообщает, что сейчас канун праздника (до полуночи по Екатеринбургу).
func (h Holiday) IsEve() bool {
	return h == ChristmasEve || h == OrthodoxChristmasEve || h == NewYearEve || h == OldNewYearEve || h == ChineseNewYearEve
}

// SizeLabel — подпись длины в ответе на /pen.
func (h Holiday) SizeLabel() string {
	switch h {
	case Christmas, ChristmasEve:
		return "Твой рождественский сайз"
	case OrthodoxChristmas, OrthodoxChristmasEve:
		return "Твой православный рождественский сайз"
	case NewYear, NewYearEve:
		return "Твой новогодний сайз"
	case OldNewYear, OldNewYearEve:
		return "Твой старо-новогодний сайз"
	case ChineseNewYear, ChineseNewYearEve:
		return "Твой драконий сайз"
	}
	return "Твой сайз"
}

// Greeting — короткое поздравление с учётом кануна (до полуночи Екб) и самого праздника.
func (h Holiday) Greeting() string {
	switch h {
	case ChristmasEve, OrthodoxChristmasEve:
		return "С наступающим Рождеством!"
	case Christmas, OrthodoxChristmas:
		return "С наступившим Рождеством!"
	case NewYearEve:
		return "С наступающим Новым годом!"
	case NewYear:
		return "С наступившим Новым годом!"
	case OldNewYearEve:
		return "С наступающим старым Новым годом!"
	case OldNewYear:
		return "С наступившим старым Новым годом!"
	case ChineseNewYearEve:
		return "С наступающим китайским Новым годом! 🏮"
	case ChineseNewYear:
		return "С наступившим китайским Новым годом! 🏮"
	}
	return ""
}

package holiday_test

import (
	"testing"
	"time"

	"github.com/denis7c9/super_cm_bot/internal/holiday"
)

func TestAt(t *testing.T) {
	tests := []struct {
		date string
		want holiday.Holiday
	}{
		{"2026-12-23", holiday.None},
		{"2026-12-24", holiday.ChristmasEve},
		{"2026-12-25", holiday.Christmas},
		{"2026-12-26", holiday.None},
		{"2026-12-30", holiday.None},
		{"2026-12-31", holiday.NewYearEve},
		{"2027-01-01", holiday.NewYear},
		{"2027-01-05", holiday.NewYear},
		{"2027-01-06", holiday.OrthodoxChristmasEve},
		{"2027-01-07", holiday.OrthodoxChristmas},
		{"2027-01-08", holiday.NewYear},
		{"2027-01-10", holiday.NewYear},
		{"2027-01-11", holiday.None},
		{"2027-01-12", holiday.None},
		{"2027-01-13", holiday.OldNewYearEve},
		{"2027-01-14", holiday.OldNewYear},
		{"2027-01-15", holiday.None},
		{"2027-02-04", holiday.None},
		{"2027-02-05", holiday.ChineseNewYearEve},
		{"2027-02-06", holiday.ChineseNewYear},
		{"2027-02-12", holiday.ChineseNewYear},
		{"2027-02-13", holiday.None},
		{"2028-01-25", holiday.ChineseNewYearEve},
		{"2028-01-26", holiday.ChineseNewYear},
		{"2028-02-01", holiday.ChineseNewYear},
		{"2028-02-02", holiday.None},
		{"2029-02-12", holiday.ChineseNewYearEve},
		{"2029-02-13", holiday.ChineseNewYear},
		{"2030-02-02", holiday.ChineseNewYearEve},
		{"2030-02-03", holiday.ChineseNewYear},
		{"2031-02-01", holiday.None}, // даты после 2030 года не заданы
	}
	for _, tt := range tests {
		now, err := time.Parse(time.DateOnly, tt.date)
		if err != nil {
			t.Fatal(err)
		}
		if got := holiday.At(now); got != tt.want {
			t.Errorf("holiday.At(%s) = %v, want %v", tt.date, got, tt.want)
		}
	}
}

func TestAtYekaterinburgMidnightBoundariesUTC(t *testing.T) {
	tests := []struct {
		utc  string
		want holiday.Holiday
	}{
		// Christmas: 24 Dec -> 25 Dec
		{"2026-12-23T18:59:59Z", holiday.None},
		{"2026-12-23T19:00:00Z", holiday.ChristmasEve},
		{"2026-12-24T18:59:59Z", holiday.ChristmasEve},
		{"2026-12-24T19:00:00Z", holiday.Christmas},
		{"2026-12-25T18:59:59Z", holiday.Christmas},
		{"2026-12-25T19:00:00Z", holiday.None},
		// New Year: 31 Dec -> 1 Jan
		{"2026-12-30T18:59:59Z", holiday.None},
		{"2026-12-30T19:00:00Z", holiday.NewYearEve},
		{"2026-12-31T18:59:59Z", holiday.NewYearEve},
		{"2026-12-31T19:00:00Z", holiday.NewYear},
		// Orthodox Christmas takes priority over New Year (6 Jan -> 7 Jan)
		{"2027-01-05T18:59:59Z", holiday.NewYear},
		{"2027-01-05T19:00:00Z", holiday.OrthodoxChristmasEve},
		{"2027-01-06T18:59:59Z", holiday.OrthodoxChristmasEve},
		{"2027-01-06T19:00:00Z", holiday.OrthodoxChristmas},
		{"2027-01-07T18:59:59Z", holiday.OrthodoxChristmas},
		{"2027-01-07T19:00:00Z", holiday.NewYear},
		{"2027-01-10T18:59:59Z", holiday.NewYear},
		{"2027-01-10T19:00:00Z", holiday.None},
		// Old New Year: 13 Jan -> 14 Jan
		{"2027-01-12T18:59:59Z", holiday.None},
		{"2027-01-12T19:00:00Z", holiday.OldNewYearEve},
		{"2027-01-13T18:59:59Z", holiday.OldNewYearEve},
		{"2027-01-13T19:00:00Z", holiday.OldNewYear},
		{"2027-01-14T18:59:59Z", holiday.OldNewYear},
		{"2027-01-14T19:00:00Z", holiday.None},
		// Chinese New Year: 5 Feb 2027 eve -> 6 Feb 2027 day
		{"2027-02-04T18:59:59Z", holiday.None},
		{"2027-02-04T19:00:00Z", holiday.ChineseNewYearEve},
		{"2027-02-05T18:59:59Z", holiday.ChineseNewYearEve},
		{"2027-02-05T19:00:00Z", holiday.ChineseNewYear},
		{"2027-02-12T18:59:59Z", holiday.ChineseNewYear},
		{"2027-02-12T19:00:00Z", holiday.None},
	}
	for _, tt := range tests {
		now, err := time.Parse(time.RFC3339, tt.utc)
		if err != nil {
			t.Fatal(err)
		}
		if got := holiday.At(now); got != tt.want {
			t.Errorf("holiday.At(%s) = %v, want %v", tt.utc, got, tt.want)
		}
	}
}

func TestSizeLabelsAndGreetings(t *testing.T) {
	wantLabels := map[holiday.Holiday]string{
		holiday.None:                 "Твой сайз",
		holiday.ChristmasEve:         "Твой рождественский сайз",
		holiday.Christmas:            "Твой рождественский сайз",
		holiday.OrthodoxChristmasEve: "Твой православный рождественский сайз",
		holiday.OrthodoxChristmas:    "Твой православный рождественский сайз",
		holiday.NewYearEve:           "Твой новогодний сайз",
		holiday.NewYear:              "Твой новогодний сайз",
		holiday.OldNewYearEve:        "Твой старо-новогодний сайз",
		holiday.OldNewYear:           "Твой старо-новогодний сайз",
		holiday.ChineseNewYearEve:    "Твой драконий сайз",
		holiday.ChineseNewYear:       "Твой драконий сайз",
	}
	for h, label := range wantLabels {
		if got := h.SizeLabel(); got != label {
			t.Errorf("SizeLabel(%v) = %q, want %q", h, got, label)
		}
	}

	wantGreetings := map[holiday.Holiday]string{
		holiday.None:                 "",
		holiday.ChristmasEve:         "С наступающим Рождеством!",
		holiday.Christmas:            "С наступившим Рождеством!",
		holiday.OrthodoxChristmasEve: "С наступающим Рождеством!",
		holiday.OrthodoxChristmas:    "С наступившим Рождеством!",
		holiday.NewYearEve:           "С наступающим Новым годом!",
		holiday.NewYear:              "С наступившим Новым годом!",
		holiday.OldNewYearEve:        "С наступающим старым Новым годом!",
		holiday.OldNewYear:           "С наступившим старым Новым годом!",
		holiday.ChineseNewYearEve:    "С наступающим китайским Новым годом! 🏮",
		holiday.ChineseNewYear:       "С наступившим китайским Новым годом! 🏮",
	}
	for h, greeting := range wantGreetings {
		if got := h.Greeting(); got != greeting {
			t.Errorf("Greeting(%v) = %q, want %q", h, got, greeting)
		}
	}
}

func TestMultiplierAppliesToEveryHoliday(t *testing.T) {
	all := []holiday.Holiday{
		holiday.ChristmasEve, holiday.Christmas,
		holiday.OrthodoxChristmasEve, holiday.OrthodoxChristmas,
		holiday.NewYearEve, holiday.NewYear,
		holiday.OldNewYearEve, holiday.OldNewYear,
		holiday.ChineseNewYearEve, holiday.ChineseNewYear,
	}
	for _, h := range all {
		boosted := false
		for i := 0; i < 500; i++ {
			if m := h.SpinMultiplier(); m < 1 || m > 5 {
				t.Fatalf("multiplier %d out of range for %v", m, h)
			} else if m > 1 {
				boosted = true
			}
		}
		if !boosted {
			t.Errorf("holiday %v never boosted a spin", h)
		}
	}
	for i := 0; i < 500; i++ {
		if m := holiday.None.SpinMultiplier(); m != 1 {
			t.Fatalf("regular day multiplier = %d", m)
		}
	}
}

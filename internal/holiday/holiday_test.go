package holiday_test

import (
	"testing"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/holiday"
)

func TestAt(t *testing.T) {
	tests := []struct {
		date string
		want holiday.Holiday
	}{
		{"2026-12-23", holiday.None},
		{"2026-12-24", holiday.Christmas},
		{"2026-12-25", holiday.Christmas},
		{"2026-12-26", holiday.None},
		{"2026-12-30", holiday.None},
		{"2026-12-31", holiday.NewYear},
		{"2027-01-01", holiday.NewYear},
		{"2027-01-05", holiday.NewYear},
		{"2027-01-06", holiday.OrthodoxChristmas},
		{"2027-01-07", holiday.OrthodoxChristmas},
		{"2027-01-08", holiday.NewYear},
		{"2027-01-10", holiday.NewYear},
		{"2027-01-11", holiday.None},
		{"2027-01-12", holiday.None},
		{"2027-01-13", holiday.OldNewYear},
		{"2027-01-14", holiday.OldNewYear},
		{"2027-01-15", holiday.None},
		{"2027-02-04", holiday.None},
		{"2027-02-05", holiday.ChineseNewYear},
		{"2027-02-06", holiday.ChineseNewYear},
		{"2027-02-12", holiday.ChineseNewYear},
		{"2027-02-13", holiday.None},
		{"2028-01-25", holiday.ChineseNewYear},
		{"2028-02-01", holiday.ChineseNewYear},
		{"2028-02-02", holiday.None},
		{"2029-02-12", holiday.ChineseNewYear},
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

func TestSizeLabels(t *testing.T) {
	want := map[holiday.Holiday]string{
		holiday.None:              "Твой сайз",
		holiday.Christmas:         "Твой рождественский сайз",
		holiday.OrthodoxChristmas: "Твой православный рождественский сайз",
		holiday.NewYear:           "Твой новогодний сайз",
		holiday.OldNewYear:        "Твой старо-новогодний сайз",
		holiday.ChineseNewYear:    "Твой драконий сайз",
	}
	for h, label := range want {
		if got := h.SizeLabel(); got != label {
			t.Errorf("SizeLabel(%v) = %q, want %q", h, got, label)
		}
	}
}

func TestMultiplierAppliesToEveryHoliday(t *testing.T) {
	for _, h := range []holiday.Holiday{holiday.Christmas, holiday.OrthodoxChristmas, holiday.NewYear, holiday.OldNewYear, holiday.ChineseNewYear} {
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

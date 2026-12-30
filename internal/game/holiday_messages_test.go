package game

import (
	"strings"
	"testing"

	"github.com/denis7c9/super_cm_bot/internal/holiday"
)

func TestSkipMessagesDistinguishEveAndDay(t *testing.T) {
	tests := []struct {
		h            holiday.Holiday
		wantContains string
		wantNot      string
	}{
		{holiday.ChristmasEve, "С наступающим Рождеством!", "С наступившим"},
		{holiday.Christmas, "С наступившим Рождеством!", "С наступающим"},
		{holiday.OrthodoxChristmasEve, "С наступающим Рождеством!", "С наступившим"},
		{holiday.OrthodoxChristmas, "С наступившим Рождеством!", "С наступающим"},
		{holiday.NewYearEve, "С наступающим Новым годом!", "С наступившим"},
		{holiday.NewYear, "С наступившим Новым годом!", "С наступающим"},
		{holiday.OldNewYearEve, "С наступающим старым Новым годом!", "С наступившим"},
		{holiday.OldNewYear, "С наступившим старым Новым годом!", "С наступающим"},
		{holiday.ChineseNewYearEve, "С наступающим китайским Новым годом!", "С наступившим"},
		{holiday.ChineseNewYear, "С наступившим китайским Новым годом!", "С наступающим"},
	}

	for _, tt := range tests {
		gigaMsg := skipGigaMessage(tt.h)
		if !strings.Contains(gigaMsg, tt.wantContains) || strings.Contains(gigaMsg, tt.wantNot) {
			t.Errorf("skipGigaMessage(%v) = %q, want %q and not %q", tt.h, gigaMsg, tt.wantContains, tt.wantNot)
		}
		unhMsg := skipUnhandsomeMessage(tt.h)
		if !strings.Contains(unhMsg, tt.wantContains) || strings.Contains(unhMsg, tt.wantNot) {
			t.Errorf("skipUnhandsomeMessage(%v) = %q, want %q and not %q", tt.h, unhMsg, tt.wantContains, tt.wantNot)
		}
	}
}

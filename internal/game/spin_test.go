package game

import (
	"strings"
	"testing"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/holiday"
	"github.com/denis1011101/super_cm_bot/internal/storage"
)

// TestSpinAddPenSize_AlwaysNonNegative — SpinAddPenSize (для /giga) никогда не возвращает отрицательный Size.
func TestSpinAddPenSize_AlwaysNonNegative(t *testing.T) {
	pen := storage.Pen{Size: 10, LastUpdateTime: time.Now()}
	for i := 0; i < 500; i++ {
		result := SpinAddPenSize(pen)
		if result.Size < 0 {
			t.Errorf("SpinAddPenSize returned negative Size=%d on iteration %d", result.Size, i)
		}
	}
}

// TestSpinAddPenSize_ProducesPositiveResults — за 500 итераций хоть один результат > 0.
func TestSpinAddPenSize_ProducesPositiveResults(t *testing.T) {
	pen := storage.Pen{Size: 10, LastUpdateTime: time.Now()}
	gotPositive := false
	for i := 0; i < 500; i++ {
		if SpinAddPenSize(pen).Size > 0 {
			gotPositive = true
			break
		}
	}
	if !gotPositive {
		t.Error("SpinAddPenSize never returned Size > 0 in 500 iterations")
	}
}

// TestSpinDiffPenSize_AlwaysNonPositive — SpinDiffPenSize (для /unh) никогда не возвращает положительный Size.
func TestSpinDiffPenSize_AlwaysNonPositive(t *testing.T) {
	pen := storage.Pen{Size: 50, LastUpdateTime: time.Now()}
	for i := 0; i < 500; i++ {
		result := SpinDiffPenSize(pen)
		if result.Size > 0 {
			t.Errorf("SpinDiffPenSize returned positive Size=%d on iteration %d", result.Size, i)
		}
	}
}

// TestSpinDiffPenSize_ProducesNegativeResults — за 500 итераций хоть один результат < 0.
func TestSpinDiffPenSize_ProducesNegativeResults(t *testing.T) {
	pen := storage.Pen{Size: 50, LastUpdateTime: time.Now()}
	gotNegative := false
	for i := 0; i < 500; i++ {
		if SpinDiffPenSize(pen).Size < 0 {
			gotNegative = true
			break
		}
	}
	if !gotNegative {
		t.Error("SpinDiffPenSize never returned Size < 0 in 500 iterations")
	}
}

// TestSpinPenSize_ResultTypes — SpinPenSize возвращает только допустимые типы.
func TestSpinPenSize_ResultTypes(t *testing.T) {
	allowed := map[string]bool{"ADD": true, "DIFF": true, "ZERO": true, "RESET": true, "SWAP": true}
	pen := storage.Pen{Size: 10, LastUpdateTime: time.Now()}
	for i := 0; i < 200; i++ {
		result := SpinPenSize(pen)
		if !allowed[result.ResultType] {
			t.Errorf("unexpected ResultType=%q on iteration %d", result.ResultType, i)
		}
	}
}

func TestPenRollBoundaries(t *testing.T) {
	pen := storage.Pen{Size: 45}
	for _, roll := range []int{9_810_001, 9_900_000} {
		if got := spinWithRoll(pen, roll, false); got.ResultType != "SWAP" {
			t.Errorf("roll %d: want SWAP, got %+v", roll, got)
		}
		if got := spinWithRoll(pen, roll, true); got.ResultType == "SWAP" {
			t.Errorf("/unh should never swap on roll %d", roll)
		}
	}
	if got := spinWithRoll(pen, 9_810_000, false); got.ResultType == "SWAP" || got.ResultType == "RESET" {
		t.Errorf("expected ordinary spin, got %+v", got)
	}
	for _, diffOnly := range []bool{false, true} {
		got := spinWithRoll(pen, 9_900_001, diffOnly)
		if got.ResultType != "RESET" || got.Size != -pen.Size {
			t.Errorf("expected full reset, got %+v", got)
		}
	}
	for _, size := range []int{991, 1000, 1001} {
		if got := SpinPenSize(storage.Pen{Size: size}); got.ResultType != "RESET" || got.Size != -size {
			t.Errorf("size %d: expected guaranteed reset, got %+v", size, got)
		}
	}
}

func TestPenSwap(t *testing.T) {
	t.Chdir(t.TempDir())
	db, err := storage.InitDB()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	exec := func(query string) {
		t.Helper()
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	read := func(id int64) storage.Pen {
		t.Helper()
		pen, err := storage.GetUserPen(db, id, 42)
		if err != nil {
			t.Fatal(err)
		}
		return pen
	}
	swap := func(pen storage.Pen) SpinResult { return spinWithRoll(pen, 9_850_000, false) }
	exec(`INSERT INTO pens (tg_pen_id, tg_chat_id, pen_name, pen_length, is_active, pen_last_update_at)
		VALUES (1, 42, 'alice', 23, FALSE, NULL),
		       (2, 42, 'bob', 71, TRUE, '2026-01-01 10:00:00'),
		       (3, 42, 'inactive', 88, FALSE, NULL),
		       (4, 99, 'elsewhere', 99, TRUE, NULL)`)

	svc := NewService(db, nil, 0)
	before := read(2)
	exec(`CREATE TRIGGER reject_swap BEFORE UPDATE ON pens WHEN OLD.tg_pen_id = 2
		BEGIN SELECT RAISE(IGNORE); END`)
	if _, err := svc.spinPen(1, 42, holiday.None, swap); err == nil {
		t.Fatal("expected partner write to fail")
	}
	if got := read(1); got.Size != 23 || !got.LastUpdateTime.IsZero() {
		t.Fatalf("failed swap spent a spin: %+v", got)
	}
	exec("DROP TRIGGER reject_swap")

	reply, err := svc.spinPen(1, 42, holiday.Christmas, swap)
	if err != nil || !strings.Contains(reply, "сайз: 71 см") || !strings.Contains(reply, "@bob") || !strings.Contains(reply, "23 см") {
		t.Fatalf("unexpected swap reply %q, err=%v", reply, err)
	}
	if got := read(1); got.Size != 71 || got.LastUpdateTime.IsZero() {
		t.Fatalf("initiator after swap: %+v", got)
	}
	if got := read(2); got.Size != 23 || !got.LastUpdateTime.Equal(before.LastUpdateTime) {
		t.Fatalf("partner after swap: %+v", got)
	}
	if reply, err := svc.spinPen(1, 42, holiday.None, swap); err != nil || reply != "" {
		t.Fatalf("cooldown should block second swap: %q, %v", reply, err)
	}

	exec("UPDATE pens SET is_active = FALSE WHERE tg_pen_id = 2")
	exec("UPDATE pens SET pen_last_update_at = NULL WHERE tg_pen_id = 1")
	reply, err = svc.spinPen(1, 42, holiday.None, swap)
	if err != nil || !strings.Contains(reply, "сайз") || strings.Contains(reply, "@bob") {
		t.Fatalf("expected ordinary spin with no partner: %q, %v", reply, err)
	}
	if got := read(1); got.Size < 66 || got.Size > 76 || got.LastUpdateTime.IsZero() {
		t.Fatalf("unexpected fallback spin: %+v", got)
	}
}

// TestSpinSkipAction_RarelyTrue — SpinSkipAction возвращает true редко (~1%).
func TestSpinSkipAction_RarelyTrue(t *testing.T) {
	const n = 1000
	trueCount := 0
	for i := 0; i < n; i++ {
		if SpinSkipAction() {
			trueCount++
		}
	}

	if trueCount == 0 {
		t.Errorf("SpinSkipAction never returned true in %d iterations (expected ~1%%)", n)
	}
	if trueCount > n/5 {
		t.Errorf("SpinSkipAction returned true too often: %d/%d", trueCount, n)
	}
}

// TestSelectRandomMember_AlwaysFromList — SelectRandomMember всегда возвращает элемент из переданного слайса.
func TestSelectRandomMember_AlwaysFromList(t *testing.T) {
	members := []storage.Member{
		{ID: 1, Name: "alice"},
		{ID: 2, Name: "bob"},
		{ID: 3, Name: "carol"},
	}
	ids := map[int64]bool{1: true, 2: true, 3: true}

	for i := 0; i < 300; i++ {
		m := SelectRandomMember(members)
		if !ids[m.ID] {
			t.Errorf("SelectRandomMember returned member not in list: %+v", m)
		}
	}
}

// TestSelectRandomMember_EmptyList — пустой список возвращает нулевой Member.
func TestSelectRandomMember_EmptyList(t *testing.T) {
	m := SelectRandomMember([]storage.Member{})
	if m.ID != 0 || m.Name != "" {
		t.Errorf("expected zero Member for empty list, got %+v", m)
	}
}

// TestSelectRandomMember_SingleMember — единственный участник всегда выбирается.
func TestSelectRandomMember_SingleMember(t *testing.T) {
	members := []storage.Member{{ID: 42, Name: "solo"}}
	for i := 0; i < 50; i++ {
		m := SelectRandomMember(members)
		if m.ID != 42 {
			t.Errorf("expected ID=42, got %+v", m)
		}
	}
}

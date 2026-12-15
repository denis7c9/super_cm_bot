package game

import (
	"testing"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/config"
)

func TestCheckIsSpinNotLegalDevelopmentCooldown(t *testing.T) {
	t.Setenv("ENVIRONMENT", "development")
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	svc := NewService(nil, nil, cfg.SpinCooldown())

	if !svc.checkIsSpinNotLegal(time.Now().Add(-2 * time.Second)) {
		t.Error("expected a recent update to be blocked in development")
	}
	if svc.checkIsSpinNotLegal(time.Now().Add(-5 * time.Second)) {
		t.Error("expected the development cooldown to expire after 4 seconds")
	}
}

func TestCheckIsSpinNotLegal(t *testing.T) {
	svc := NewService(nil, nil, 0)

	lastUpdate := time.Now().Add(-3 * time.Hour)
	if !svc.checkIsSpinNotLegal(lastUpdate) {
		t.Errorf("Expected true, but got false")
	}

	lastUpdate = time.Now().Add(-4 * time.Hour)
	if svc.checkIsSpinNotLegal(lastUpdate) {
		t.Errorf("Expected false, but got true")
	}

	lastUpdate = time.Now().Add(-5 * time.Hour)
	if svc.checkIsSpinNotLegal(lastUpdate) {
		t.Errorf("Expected false, but got true")
	}

	lastUpdate = time.Now().Add(-23 * time.Hour)
	if svc.checkIsSpinNotLegal(lastUpdate) {
		t.Errorf("Expected false, but got true")
	}

	lastUpdate = time.Now().AddDate(0, 0, -1).Add(3 * time.Hour)
	if svc.checkIsSpinNotLegal(lastUpdate) {
		t.Errorf("Expected false, but got true")
	}

	lastUpdate = time.Now().Add(-24 * time.Hour)
	if svc.checkIsSpinNotLegal(lastUpdate) {
		t.Errorf("Expected false, but got true")
	}

	lastUpdate = time.Time{}
	if svc.checkIsSpinNotLegal(lastUpdate) {
		t.Errorf("Expected false, but got true")
	}
}

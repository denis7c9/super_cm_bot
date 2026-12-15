package game

import "testing"

func TestAveragePenMass(t *testing.T) {
	for i := 0; i < 100; i++ {
		mass, err := averagePenMass()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if mass < 130 || mass > 140 {
			t.Errorf("mass out of range: got %d", mass)
		}
	}
}

func TestKineticEnergy(t *testing.T) {
	for v := 0; v <= 5; v++ {
		energy, err := kineticEnergy(v)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if energy < 0 {
			t.Errorf("energy should not be negative: got %d", energy)
		}
	}
}

func TestPotentialEnergy(t *testing.T) {
	for h := 0; h <= 5; h++ {
		energy, err := potentialEnergy(h)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if energy < 0 {
			t.Errorf("energy should not be negative: got %d", energy)
		}
	}
}

func TestAverageVoltage(t *testing.T) {
	for i := 0; i < 100; i++ {
		voltage, err := averageVoltage()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if voltage < 1 || voltage > 100 {
			t.Errorf("voltage out of range: got %d", voltage)
		}
	}
}

func TestOhmLaw(t *testing.T) {
	for r := 1; r <= 5; r++ {
		val, err := ohmLaw(r)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if val < 0 {
			t.Errorf("ohmLaw result should not be negative: got %d", val)
		}
	}
	_, err := ohmLaw(0)
	if err == nil {
		t.Error("expected error for resistance=0, got nil")
	}
}

func TestNormalizeGigaAddSize_ClampsToRange(t *testing.T) {
	cases := []struct {
		input int
		want  int
	}{
		{input: -10, want: 1},
		{input: 0, want: 1},
		{input: 1, want: 1},
		{input: 7, want: 7},
		{input: 15, want: 15},
		{input: 16, want: 15},
		{input: 100, want: 15},
	}

	for _, tc := range cases {
		got := normalizeGigaAddSize(tc.input)
		if got != tc.want {
			t.Errorf("normalizeGigaAddSize(%d) = %d, want %d", tc.input, got, tc.want)
		}
	}
}

func TestGigaDerivedAddSize_AlwaysWithinBaseRange(t *testing.T) {
	for i := 0; i < 100; i++ {
		for spinSize := 0; spinSize <= 5; spinSize++ {
			kineticRaw, err := kineticEnergy(spinSize)
			if err != nil {
				t.Fatalf("kineticEnergy(%d) unexpected error: %v", spinSize, err)
			}
			kineticAddSize := normalizeGigaAddSize(kineticRaw / 70)
			if kineticAddSize < 1 || kineticAddSize > 15 {
				t.Fatalf("kinetic addSize out of range: got %d for spinSize=%d", kineticAddSize, spinSize)
			}

			potentialRaw, err := potentialEnergy(spinSize)
			if err != nil {
				t.Fatalf("potentialEnergy(%d) unexpected error: %v", spinSize, err)
			}
			potentialAddSize := normalizeGigaAddSize(potentialRaw / 330)
			if potentialAddSize < 1 || potentialAddSize > 15 {
				t.Fatalf("potential addSize out of range: got %d for spinSize=%d", potentialAddSize, spinSize)
			}

			resistance := spinSize
			if resistance == 0 {
				resistance = 1
			}
			ohmRaw, err := ohmLaw(resistance)
			if err != nil {
				t.Fatalf("ohmLaw(%d) unexpected error: %v", resistance, err)
			}
			ohmAddSize := normalizeGigaAddSize(ohmRaw / 2)
			if ohmAddSize < 1 || ohmAddSize > 15 {
				t.Fatalf("ohm addSize out of range: got %d for resistance=%d", ohmAddSize, resistance)
			}
		}
	}
}

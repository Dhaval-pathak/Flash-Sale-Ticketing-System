package store

import "testing"

func TestMultiplyMoney_ExactCents(t *testing.T) {
	cases := []struct {
		price string
		qty   int
		want  string
	}{
		{"99.99", 1, "99.99"},
		{"99.99", 3, "299.97"},
		{"29.99", 5, "149.95"},
		{"4999.00", 2, "9998.00"},
	}
	for _, tc := range cases {
		got := multiplyMoney(tc.price, tc.qty)
		if got != tc.want {
			t.Fatalf("multiplyMoney(%q, %d) = %q, want %q", tc.price, tc.qty, got, tc.want)
		}
	}
}

func TestComputeDynamicPrice_SurgeTiers(t *testing.T) {
	eff, pct, reason := ComputeDynamicPrice("1000.00", "1000.00", "1800.00", 10, 8, true)
	if eff != "1000.00" || pct != 0 || reason != "Early Bird" {
		t.Fatalf("expected Early Bird 1000.00 (0%%), got %s (%d%%, %s)", eff, pct, reason)
	}

	eff, pct, reason = ComputeDynamicPrice("1000.00", "1000.00", "1800.00", 10, 4, true)
	if eff != "1150.00" || pct != 15 || reason != "Filling Fast (+15%)" {
		t.Fatalf("expected +15%% 1150.00, got %s (%d%%, %s)", eff, pct, reason)
	}

	eff, pct, reason = ComputeDynamicPrice("1000.00", "1000.00", "1800.00", 10, 2, true)
	if eff != "1350.00" || pct != 35 || reason != "High Demand (+35%)" {
		t.Fatalf("expected +35%% 1350.00, got %s (%d%%, %s)", eff, pct, reason)
	}

	// Clamped to max_price (1500.00 instead of 1600.00)
	eff, pct, _ = ComputeDynamicPrice("1000.00", "1000.00", "1500.00", 10, 1, true)
	if eff != "1500.00" || pct != 50 {
		t.Fatalf("expected clamped 1500.00 (50%%), got %s (%d%%)", eff, pct)
	}
}

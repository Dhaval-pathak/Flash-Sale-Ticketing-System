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
		{"10.00", 2, "20.00"},
	}
	for _, tc := range cases {
		got := multiplyMoney(tc.price, tc.qty)
		if got != tc.want {
			t.Fatalf("multiplyMoney(%q, %d) = %q, want %q", tc.price, tc.qty, got, tc.want)
		}
	}
}

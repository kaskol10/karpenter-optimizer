package api

import "testing"

func TestAmounts(t *testing.T) {
	for _, c := range []struct {
		v                   float64
		whole, amount, text string
	}{
		{0, "0", "0.00", "$0.00"},
		{-0.2, "0", "-0.20", "$-0.20"},
		{9.5, "10", "9.50", "$9.50"},
		{12.4, "12", "12.40", "$12"},
		{999.99, "1,000", "999.99", "$1,000"},
		{999.996, "1,000", "1,000", "$1,000"},
		{2345.67, "2,346", "2,346", "$2,346"},
		{1234567, "1,234,567", "1,234,567", "$1,234,567"},
		{-1234, "-1,234", "-1,234", "$-1,234"},
	} {
		if got := whole(c.v); got != c.whole {
			t.Errorf("whole(%v) = %q, want %q", c.v, got, c.whole)
		}
		if got := amount(c.v); got != c.amount {
			t.Errorf("amount(%v) = %q, want %q", c.v, got, c.amount)
		}
		if got := moneyText("$", c.v); got != c.text {
			t.Errorf("moneyText(%v) = %q, want %q", c.v, got, c.text)
		}
	}
}

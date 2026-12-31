package api

import (
	"math"
	"strconv"
)

// whole is an amount without cents and with its thousands apart: 12,345.
func whole(v float64) string {
	digits := strconv.FormatFloat(math.Abs(v), 'f', 0, 64)
	for i := len(digits) - 3; i > 0; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	if v < 0 && digits != "0" {
		return "-" + digits
	}
	return digits
}

// amount is an amount as the pages write it: cents below a thousand only. In
// an estimate of thousands they say nothing.
func amount(v float64) string {
	if text := strconv.FormatFloat(v, 'f', 2, 64); math.Abs(v) < 999.995 {
		return text
	}
	return whole(v)
}

// moneyText keeps cents only where they matter.
func moneyText(currency string, v float64) string {
	if v < 10 {
		return currency + amount(v)
	}
	return currency + whole(v)
}

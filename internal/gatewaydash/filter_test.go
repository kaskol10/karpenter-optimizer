package gatewaydash

import (
	"strings"
	"testing"
	"time"
)

func TestFilterMatchersEscapeValues(t *testing.T) {
	f := Filter{Team: `a"b\c` + "\nd", Model: "llama", Key: "k1"}
	want := `{api_key_alias="k1",requested_model="llama",team_alias="a\"b\\c\nd"}`
	if got := f.matchers(); got != want {
		t.Fatalf("got %s\nwant %s", got, want)
	}
	if got := (Filter{}).matchers(); got != "" {
		t.Fatalf("empty: %q", got)
	}
}

func TestFilterValidateAndResolve(t *testing.T) {
	for _, r := range []string{"", "24h", "7d", "30d", "month"} {
		if err := (Filter{Range: r}).Validate(); err != nil {
			t.Errorf("%q: %v", r, err)
		}
	}
	if err := (Filter{Range: "1y"}).Validate(); err != ErrBadRange {
		t.Errorf("1y: %v", err)
	}
	if err := (Filter{Team: strings.Repeat("x", 300)}).Validate(); err == nil {
		t.Error("long value accepted")
	}

	now := time.Date(2026, 11, 17, 15, 30, 0, 0, time.UTC)
	cases := map[string]time.Duration{"24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "30d": 30 * 24 * time.Hour}
	for r, span := range cases {
		w := Filter{Range: r}.Resolve(now)
		if w.To != now || w.To.Sub(w.From) != span {
			t.Errorf("%s: %v", r, w)
		}
	}
	w := Filter{}.Resolve(now.In(time.FixedZone("x", 3600)))
	if !w.From.Equal(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("month starts at %v", w.From)
	}
}

func TestFilterWindowMovesInSteps(t *testing.T) {
	at := time.Date(2026, 11, 17, 15, 33, 20, 0, time.UTC)
	to := time.Date(2026, 11, 17, 15, 30, 0, 0, time.UTC)
	if w := (Filter{Range: "24h"}).window(at); w.To != to || w.From != to.Add(-day) {
		t.Errorf("24h: %v", w)
	}
	if w := (Filter{Range: "7d"}).window(at); w.To != to || w.From != time.Date(2026, 11, 10, 15, 0, 0, 0, time.UTC) {
		t.Errorf("7d: %v", w)
	}
	first := time.Date(2026, 11, 1, 0, 2, 0, 0, time.UTC)
	if w := (Filter{}).window(first); w.To != first || !w.From.Before(w.To) {
		t.Errorf("the month's first minutes: %v", w)
	}
}

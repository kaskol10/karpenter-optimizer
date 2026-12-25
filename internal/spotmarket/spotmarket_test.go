package spotmarket

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func listing(asOf time.Time) string { return listingWithBands(asOf, asOf) }

func listingWithBands(asOf, bandsAsOf time.Time) string {
	return fmt.Sprintf(`{"dataAsOf":%q,"bandsAsOf":%q,"rows":[
 {"instanceType":"c5.xlarge","evictionRate":0,"spotUsdPerHour":0.075,"spotPriceSource":"market","bandChange7d":0},
 {"instanceType":"c6a.xlarge","evictionRate":3,"spotUsdPerHour":0.082,"spotPriceSource":"market","bandChange7d":1},
 {"instanceType":"x1.metal","evictionRate":4,"spotUsdPerHour":3.1,"spotPriceSource":"estimated","bandChange7d":null},
 {"instanceType":"odd.large","evictionRate":9,"spotUsdPerHour":null}
]}`, asOf.UTC().Format(time.RFC3339), bandsAsOf.UTC().Format(time.RFC3339))
}

func market(t *testing.T, h http.HandlerFunc) *Market {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	m, err := New(srv.URL+"/", "eu-west-1")
	if err != nil || m == nil {
		t.Fatalf("New = %v, %v", m, err)
	}
	return m
}

func TestLookup(t *testing.T) {
	t.Parallel()
	var query string
	m := market(t, func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.Path + "?" + r.URL.RawQuery
		_, _ = fmt.Fprint(w, listing(time.Now()))
	})
	if err := m.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Only the region leaves the cluster.
	if want := "/api/v1/rows?limit=0&os=Linux&region=eu-west-1"; query != want {
		t.Errorf("request = %s, want %s", query, want)
	}
	if o, ok := m.Lookup("C6a.xlarge"); !ok || o.PricePerHour != 0.082 || o.BandLabel() != "15-20%" || o.BandChange7d == nil || *o.BandChange7d != 1 {
		t.Errorf("c6a.xlarge = %+v, %v", o, ok)
	}
	if o, ok := m.Lookup("x1.metal"); !ok || o.PricePerHour != 0 || o.BandLabel() != ">20%" || o.BandChange7d != nil {
		t.Errorf("a derived price must not pass as a market price: %+v, %v", o, ok)
	}
	if o, ok := m.Lookup("odd.large"); !ok || o.BandLabel() != "" || o.PricePerHour != 0 {
		t.Errorf("an unknown band has no label: %+v, %v", o, ok)
	}
	if _, ok := m.Lookup("m5.large"); ok {
		t.Error("m5.large is not listed")
	}
	if m.Source() != "127.0.0.1" || m.AsOf().IsZero() {
		t.Errorf("source %q, as of %v", m.Source(), m.AsOf())
	}
}

func TestOldDataIsNotUsed(t *testing.T) {
	t.Parallel()
	m := market(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, listing(time.Now().Add(-8*24*time.Hour)))
	})
	if err := m.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Lookup("c5.xlarge"); ok || !m.AsOf().IsZero() {
		t.Error("data older than a week is not a market price")
	}
}

// AWS can leave its bands unchanged for months while prices stay current.
func TestOldBandsAreUnknownButPricesStay(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"nine months old": listingWithBands(time.Now(), time.Now().AddDate(0, -9, 0)),
		"no date":         strings.Replace(listing(time.Now()), `"bandsAsOf"`, `"other"`, 1),
	} {
		m := market(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, body) })
		if err := m.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
		o, ok := m.Lookup("c6a.xlarge")
		if !ok || o.PricePerHour != 0.082 {
			t.Errorf("%s: the price was lost: %+v, %v", name, o, ok)
		}
		if o.BandLabel() != "" || o.Band != -1 || o.BandChange7d != nil || !m.BandsAsOf().IsZero() {
			t.Errorf("%s: the band was used: %+v, as of %v", name, o, m.BandsAsOf())
		}
		if m.AsOf().IsZero() {
			t.Errorf("%s: prices are current", name)
		}
	}
}

func TestFailedRefreshKeepsTheLastListing(t *testing.T) {
	t.Parallel()
	answer := func(w http.ResponseWriter) { _, _ = fmt.Fprint(w, listing(time.Now())) }
	m := market(t, func(w http.ResponseWriter, _ *http.Request) { answer(w) })
	if err := m.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]func(http.ResponseWriter){
		"error":    func(w http.ResponseWriter) { w.WriteHeader(http.StatusTooManyRequests) },
		"not json": func(w http.ResponseWriter) { _, _ = fmt.Fprint(w, "<html>") },
		"empty":    func(w http.ResponseWriter) { _, _ = fmt.Fprint(w, `{"rows":[]}`) },
	} {
		answer = bad
		if err := m.Refresh(context.Background()); err == nil {
			t.Errorf("%s: want an error", name)
		}
		if _, ok := m.Lookup("c5.xlarge"); !ok {
			t.Errorf("%s: the last listing was lost", name)
		}
	}
}

func TestOff(t *testing.T) {
	t.Parallel()
	for _, c := range [][2]string{{"", "eu-west-1"}, {"https://canispot.ai", ""}, {"https://canispot.ai", "cn-north-1"}} {
		m, err := New(c[0], c[1])
		if m != nil || err != nil {
			t.Errorf("New(%q, %q) = %v, %v; want off", c[0], c[1], m, err)
		}
	}
	if _, err := New("canispot.ai", "eu-west-1"); err == nil {
		t.Error("a URL without a scheme must be refused")
	}
	// A nil market answers like one that knows nothing.
	var m *Market
	if _, ok := m.Lookup("c5.xlarge"); ok || m.Source() != "" || !m.AsOf().IsZero() {
		t.Error("nil market must be empty")
	}
	m.Run(context.Background())
}

func TestRunStopsWithItsContext(t *testing.T) {
	t.Parallel()
	m := market(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, listing(time.Now())) })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	if _, ok := m.Lookup("c5.xlarge"); !ok {
		t.Error("a lookup right after the start waits for the first read")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop")
	}
}

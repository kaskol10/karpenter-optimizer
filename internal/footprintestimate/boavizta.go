package footprintestimate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// DefaultLifetimeYears is how long the hardware is assumed to serve.
const DefaultLifetimeYears = 6

const hoursPerYear = 8760

// Boavizta reads instance profiles from a BoaviztAPI server
// (https://github.com/Boavizta/boaviztapi), normally one running next to the
// optimizer. Only instance types and CPU loads are sent.
type Boavizta struct {
	URL string
	// LifetimeYears spreads the manufacturing footprint
	// (DefaultLifetimeYears when zero).
	LifetimeYears float64
	Client        *http.Client

	mu    sync.Mutex
	cache map[string]*Profile // nil value: unknown type
}

// profileHours is the duration asked for: the API rounds impacts to a few
// digits, which an hour of a small instance would lose.
const profileHours = 1000

func (b *Boavizta) Profile(ctx context.Context, instanceType string, cpuLoadPct int) (Profile, bool, error) {
	key := fmt.Sprintf("%s@%d", instanceType, cpuLoadPct)
	b.mu.Lock()
	p, hit := b.cache[key]
	b.mu.Unlock()
	if !hit {
		var err error
		if p, err = b.fetch(ctx, instanceType, cpuLoadPct); err != nil {
			return Profile{}, false, err
		}
		b.mu.Lock()
		if b.cache == nil {
			b.cache = map[string]*Profile{}
		}
		b.cache[key] = p
		b.mu.Unlock()
	}
	if p == nil {
		return Profile{}, false, nil
	}
	return *p, true, nil
}

type boaviztaValue struct {
	Value *float64 `json:"value"`
}

func (b *Boavizta) fetch(ctx context.Context, instanceType string, cpuLoadPct int) (*Profile, error) {
	body, err := json.Marshal(map[string]any{
		"provider": "aws", "instance_type": instanceType,
		"usage": map[string]any{"time_workload": cpuLoadPct},
	})
	if err != nil {
		return nil, err
	}
	u := fmt.Sprintf("%s/v1/cloud/instance?verbose=true&criteria=gwp&duration=%d", strings.TrimRight(b.URL, "/"), profileHours)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	client := b.Client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("boavizta: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		// A wrong URL is a 404 too: only the API's own answer about this
		// type means the type is unknown.
		var e struct {
			Detail string `json:"detail"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&e) == nil && strings.Contains(e.Detail, instanceType) {
			return nil, nil
		}
		return nil, fmt.Errorf("boavizta: HTTP 404: is the URL a BoaviztAPI server?")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("boavizta: %s: HTTP %d", instanceType, resp.StatusCode)
	}
	var out struct {
		Impacts struct {
			GWP struct {
				Embedded boaviztaValue `json:"embedded"`
			} `json:"gwp"`
		} `json:"impacts"`
		Verbose struct {
			AvgPower boaviztaValue `json:"avg_power"`
			Lifetime boaviztaValue `json:"hours_life_time"`
			GPUUnits boaviztaValue `json:"gpu_units"`
			GPU      struct {
				AvgPower boaviztaValue `json:"avg_power"` // one card
			} `json:"GPU-1"`
		} `json:"verbose"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("boavizta: %s: decode: %w", instanceType, err)
	}
	embedded, watts, life := out.Impacts.GWP.Embedded.Value, out.Verbose.AvgPower.Value, out.Verbose.Lifetime.Value
	if embedded == nil || watts == nil || life == nil {
		return nil, fmt.Errorf("boavizta: %s: answer without embedded impact, power or lifetime", instanceType)
	}
	years := b.LifetimeYears
	if years <= 0 {
		years = DefaultLifetimeYears
	}
	p := &Profile{KgPerHour: *embedded / profileHours * *life / (years * hoursPerYear), Watts: *watts}
	if n, w := out.Verbose.GPUUnits.Value, out.Verbose.GPU.AvgPower.Value; n != nil && w != nil {
		p.GPUWatts = min(*n**w, p.Watts)
	}
	return p, nil
}

package api

import (
	"sync"
	"time"
)

// keptFor is how old an answer may be to be shown while a new one is made. The
// cost sampler makes one every half hour, so there nearly always is one.
const keptFor = time.Hour

// kept is the last answer of something slow to work out. A page that is opened
// after a quiet while gets it at once, marked as being refreshed, and asks
// again: on a large cluster, or with little CPU, a new one takes many seconds.
type kept[T any] struct {
	mu      sync.Mutex
	value   *T
	at      time.Time
	tried   time.Time // when the last refresh started
	running bool
}

func (k *kept[T]) set(v *T, at time.Time) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.value, k.at = v, at
}

// old returns the last answer when it is older than ttl and may still be
// shown, and starts refresh unless that runs already. When a refresh ended
// without a new answer it returns nil: then the caller has to find out why.
func (k *kept[T]) old(now time.Time, ttl time.Duration, refresh func()) *T {
	k.mu.Lock()
	defer k.mu.Unlock()
	age := now.Sub(k.at)
	if k.value == nil || age < ttl || age > keptFor {
		return nil
	}
	if k.running {
		return k.value
	}
	if k.tried.After(k.at) {
		return nil
	}
	k.running, k.tried = true, now
	go func() {
		defer func() {
			k.mu.Lock()
			defer k.mu.Unlock()
			k.running = false
		}()
		refresh()
	}()
	return k.value
}

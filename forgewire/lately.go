package forgewire

import (
	"maps"
	"sync"
	"time"
)

// lately holds what happened under a key for as long as a ticket opens, by a
// running number. It is held in memory alone, as the tickets are.
type lately[K comparable] struct {
	at map[K]moment
	n  int64
	mu sync.Mutex
}

type moment struct {
	when time.Time
	n    int64
}

// add notes something under k, and forgets what no ticket is older than.
func (l *lately[K]) add(k K, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.at == nil {
		l.at = map[K]moment{}
	}
	maps.DeleteFunc(l.at, func(_ K, m moment) bool { return now.Sub(m.when) > ticketTTL })
	l.n++
	l.at[k] = moment{when: now, n: l.n}
}

// last is the number of what happened last, 0 before anything did.
func (l *lately[K]) last() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.n
}

// since reports whether something happened under k after number n.
func (l *lately[K]) since(k K, n int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.at[k].n > n
}

package forgewire

import (
	"sync"
	"time"
)

// remembered is how long something counts. A ticket opens for ticketTTL from the end
// of its check, and the check can have begun long before that.
const remembered = 2 * ticketTTL

// lately holds what happened under a key for as long as a ticket can ask for it, by a
// running number. It is held in memory alone, as the tickets are.
type lately struct {
	at map[string]moment
	n  int64
	// forgotten is the highest number that is not held any more.
	forgotten int64
	mu        sync.Mutex
}

type moment struct {
	when time.Time
	n    int64
}

// add notes something under k, and forgets what no ticket asks for any more.
func (l *lately) add(k string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.at == nil {
		l.at = map[string]moment{}
	}
	for old, m := range l.at {
		if now.Sub(m.when) > remembered {
			l.forgotten = max(l.forgotten, m.n)
			delete(l.at, old)
		}
	}
	l.n++
	l.at[k] = moment{when: now, n: l.n}
}

// drop takes back what was noted under k.
func (l *lately) drop(k string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.at, k)
}

// last is the number of what happened last, 0 before anything did.
func (l *lately) last() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.n
}

// has reports whether something under k is held.
func (l *lately) has(k string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, ok := l.at[k]
	return ok
}

// since reports whether something happened under k after number n, or may have: what
// is older than something forgotten is older than any ticket that opens, unless
// somebody has set the clock back.
func (l *lately) since(k string, n int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.at[k].n > n || n < l.forgotten
}

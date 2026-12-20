// Package livetap records the requests a client's own wire is handed, for
// this module's live and containment tests: the method, the escaped path and
// the answered status of each, and nothing else. Being internal, only this
// module's tests can import it.
package livetap

import (
	"slices"
	"sync"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// Record is one request the wire was handed.
type Record struct {
	Method string
	// Path is the path as sent, percent-encoded.
	Path string
	// Status is the answer's status, 0 where none arrived.
	Status int
}

// Tap collects the records of every client opened with its Option. The zero
// value is ready; it is safe concurrently.
type Tap struct {
	records []Record
	mark    int
	mu      sync.Mutex
}

// Option installs t on a client's wire, beneath the attempt hook and the
// read cache, so the redirect policy still applies to what it records, and
// over the library's own wire the address policy, the proxy and the trust
// anchors too.
func (t *Tap) Option() forgeapi.Option {
	opt, ok := link.WireTap(func(r transport.WireRecord) {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.records = append(t.records, Record(r))
	}).(forgeapi.Option)
	if !ok {
		panic("livetap: link.WireTap answers a forgeapi.Option")
	}
	return opt
}

// Mark makes later calls of Since count from now.
func (t *Tap) Mark() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.mark = len(t.records)
}

// Since is every record after the last Mark, in the order the wire was
// handed them.
func (t *Tap) Since() []Record {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.records[t.mark:])
}

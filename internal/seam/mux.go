package seam

import (
	"net/http"
	"strings"
)

// Mux is a test fake's route table: an [http.ServeMux] that keeps every
// pattern registered on it, so a fake's tests walk the routes it serves
// rather than a list kept beside them.
type Mux struct {
	patterns []string
	http.ServeMux
}

// HandleFunc registers handler for pattern, as [http.ServeMux.HandleFunc]
// does, and keeps the pattern.
func (m *Mux) HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request)) {
	m.patterns = append(m.patterns, pattern)
	m.ServeMux.HandleFunc(pattern, handler)
}

// Under is every pattern registered with a method whose path starts with
// prefix, in registration order.
func (m *Mux) Under(prefix string) []string {
	var out []string
	for _, p := range m.patterns {
		if _, path, ok := strings.Cut(p, " "); ok && strings.HasPrefix(path, prefix) {
			out = append(out, p)
		}
	}
	return out
}

// Fill is pattern's method and its path with each wildcard replaced by its
// value in values, or by "1" where values names none.
func Fill(pattern string, values map[string]string) (method, path string) {
	method, path, _ = strings.Cut(pattern, " ")
	segs := strings.Split(path, "/")
	for i, seg := range segs {
		if name, wild := strings.CutPrefix(seg, "{"); wild {
			v, named := values[strings.TrimSuffix(strings.TrimSuffix(name, "}"), "...")]
			if !named {
				v = "1"
			}
			segs[i] = v
		}
	}
	return method, strings.Join(segs, "/")
}

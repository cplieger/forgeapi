package seam

import (
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
)

// Mux is a test fake's route table: it serves each route registered on it
// as an [http.ServeMux] does and keeps every route's pattern, how many
// requests the route has served and how many it served in all, so a fake's
// tests walk the routes it serves rather than a list kept beside them, and
// see which route a request reached, if any. HandleFunc is its one way to
// register a route, each with a method, and Miss answers a request no
// route matches.
type Mux struct {
	reached map[string]*atomic.Int64
	mux     http.ServeMux
	served  atomic.Int64
}

// HandleFunc registers handler for pattern, "METHOD /path", as
// [http.ServeMux.HandleFunc] does, and keeps the pattern. It panics on a
// pattern whose method is not capital letters alone or whose path is not
// from the root, which no fake route has.
func (m *Mux) HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request)) {
	if method, path, ok := strings.Cut(pattern, " "); !ok || method == "" || strings.Trim(method, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" || !strings.HasPrefix(path, "/") {
		panic("seam: route pattern " + pattern + " names no method and path")
	}
	n := new(atomic.Int64)
	if m.reached == nil {
		m.reached = map[string]*atomic.Int64{}
	}
	m.reached[pattern] = n
	m.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		handler(w, r)
	})
}

// Reached is how many requests the route registered for pattern has
// served, 0 for a pattern none is registered for.
//
//deadset:ignore DS1102 -- the fakes' gate tests check through it that an admitted request reached its own route
func (m *Mux) Reached(pattern string) int64 {
	if n, ok := m.reached[pattern]; ok {
		return n.Load()
	}
	return 0
}

// Miss registers handler for every request no route matches.
func (m *Mux) Miss(handler func(http.ResponseWriter, *http.Request)) {
	m.mux.HandleFunc("/", handler)
}

// Served is how many requests m has served, by a route or by Miss.
//
//deadset:ignore DS1102 -- the gitea and github fakes' gate tests check through it that a refused request reached no route
func (m *Mux) Served() int64 { return m.served.Load() }

// ServeHTTP serves r by the route its method and path match.
func (m *Mux) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.served.Add(1)
	m.mux.ServeHTTP(w, r)
}

// Under is every pattern registered whose path starts with prefix, sorted.
//
//deadset:ignore DS1102 -- the fakes' gate tests (gitea/giteatest, github/githubtest, gitlab/gitlabtest) walk every repository route the fake registered through it
func (m *Mux) Under(prefix string) []string {
	var out []string
	for p := range m.reached {
		if _, path, _ := strings.Cut(p, " "); strings.HasPrefix(path, prefix) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

// Fill is pattern's method and its path with each wildcard replaced by its
// value in values, or by "1" where values names none, and a trailing {$}
// dropped.
//
//deadset:ignore DS1102 -- the fakes' gate tests build each walked route's request path through it
func Fill(pattern string, values map[string]string) (method, path string) {
	method, path, _ = strings.Cut(pattern, " ")
	segs := strings.Split(path, "/")
	for i, seg := range segs {
		if seg == "{$}" {
			segs[i] = ""
			continue
		}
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

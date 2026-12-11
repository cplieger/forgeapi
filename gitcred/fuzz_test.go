//go:build !windows

package gitcred_test

import (
	"bufio"
	"bytes"
	"net/netip"
	"strconv"
	"strings"
	"testing"
)

// fuzzBases are the records FuzzServe reads, by token: the host each was
// saved for and its path segments.
var fuzzBases = map[string]struct {
	base, host string
	path       []string
}{
	"root-token": {base: "https://forge.example", host: "forge.example"},
	"lab-token":  {base: "https://forge.example/gitlab", host: "forge.example", path: []string{"gitlab"}},
	"sub-token":  {base: "https://forge.example/gitlab/sub", host: "forge.example", path: []string{"gitlab", "sub"}},
	"v6-token":   {base: "https://[2001:db8::1]:8443", host: "[2001:db8::1]:8443"},
}

// acceptedHost is the host rule restated: a name of letters, digits, "-",
// "." and "_", or a bracketed address, then an optional port.
func acceptedHost(h string) bool {
	if h == "" {
		return false
	}
	for _, c := range []byte(h) {
		if c <= ' ' || c >= 0x7f || strings.IndexByte(`@/\%`, c) >= 0 {
			return false
		}
	}
	return true
}

// acceptedPath is the path rule restated.
func acceptedPath(p string) ([]string, bool) {
	p = strings.TrimSuffix(p, "/")
	if p == "" {
		return nil, true
	}
	segs := strings.Split(p, "/")
	for _, s := range segs {
		if s == "" || s == "." || s == ".." || strings.ContainsAny(s, `\%`) {
			return nil, false
		}
		for _, c := range []byte(s) {
			if c < ' ' || c == 0x7f {
				return nil, false
			}
		}
	}
	return segs, true
}

// FuzzServe holds every get to the input rules: a password answers only a
// block the rules accept, for a record whose host and path it names, and
// never beside quit.
func FuzzServe(f *testing.F) {
	for _, seed := range []string{
		block("protocol=https", "host=forge.example", "path=gitlab/sub/x.git"),
		block("protocol=https", "host=forge.example", "path=gitlab/x.git"),
		block("protocol=https", "host=FORGE.example:443", "path=x.git"),
		block("protocol=https", "host=forge.example"),
		block("protocol=https", "host=forge.example", "path=gitlab/../sub"),
		block("protocol=https", "host=forge.example", "path=gitlab%2Fsub"),
		block("protocol=https", "host=forge.example/gitlab", "path=x"),
		block("protocol=https", "host=[2001:db8::1]:8443", "path=x"),
		block("protocol=https", "host=[2001:db8::1%25x]:8443"),
		block("protocol=http", "host=forge.example", "path=x"),
		block("protocol=https", "host=forge.example", "host=a.example", "path=gitlab\\x"),
		"protocol=https\nhost=forge.example\npath=gitlab/\x00x\n\n",
	} {
		f.Add(seed)
	}
	s := newStore(f)
	for token, b := range fuzzBases {
		s.save(f, token, b.base, token)
	}
	h := s.helper(f, &tally{}, nil)
	f.Fuzz(func(t *testing.T, in string) {
		var out, diag bytes.Buffer
		if err := h.Serve(t.Context(), "get", strings.NewReader(in), &out, &diag); err != nil && len(in) <= 64<<10 {
			t.Fatalf("Serve = %v on a block within the bound", err)
		}
		got := map[string]string{}
		scanner := bufio.NewScanner(&out)
		for scanner.Scan() {
			k, v, _ := strings.Cut(scanner.Text(), "=")
			got[k] = v
		}
		pw, answered := got["password"]
		if !answered {
			return
		}
		if _, quit := got["quit"]; quit {
			t.Fatalf("get wrote a password and quit: %q", out.String())
		}
		attrs := map[string]string{}
		for line := range strings.Lines(in) {
			line = strings.TrimSuffix(line, "\n")
			if line == "" {
				break
			}
			if k, v, ok := strings.Cut(line, "="); ok {
				attrs[k] = v
			}
		}
		b, known := fuzzBases[pw]
		path, hasPath := attrs["path"]
		segs, pathOK := acceptedPath(path)
		switch {
		case !known:
			t.Fatalf("get answered %q, a token no record holds", pw)
		case attrs["protocol"] != "https" || !acceptedHost(attrs["host"]) || hasPath && !pathOK:
			t.Fatalf("get answered %q for a block the rules refuse: %q", pw, in)
		case !sameHost(attrs["host"], b.host):
			t.Fatalf("get answered %q, saved for %s, to host %q", pw, b.host, attrs["host"])
		case len(segs) < len(b.path) || !slicesHavePrefix(segs, b.path):
			t.Fatalf("get answered %q, saved under %v, to path %q", pw, b.path, path)
		}
	})
}

// sameHost compares two host attributes as origins: the name case-folded or
// the address parsed, the port as a number, 443 where none is named.
func sameHost(a, b string) bool {
	split := func(h string) (string, int) {
		name, port := h, "443"
		if i := strings.LastIndexByte(h, ':'); i >= 0 && !strings.HasSuffix(h, "]") {
			name, port = h[:i], h[i+1:]
		}
		n, _ := strconv.Atoi(port)
		if addr, err := netip.ParseAddr(strings.Trim(name, "[]")); err == nil {
			name = addr.String()
		}
		return strings.ToLower(name), n
	}
	an, ap := split(a)
	bn, bp := split(b)
	return an == bn && ap == bp
}

func slicesHavePrefix(s, prefix []string) bool {
	for i, p := range prefix {
		if s[i] != p {
			return false
		}
	}
	return true
}

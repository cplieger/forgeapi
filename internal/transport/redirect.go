package transport

import (
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/observe"
	"github.com/cplieger/go/ssrf/v2"
)

// redirectPolicy is this library's own redirect policy: Go's default matches on
// hostname alone and applies no hop cap. Per hop it checks the cap, the scheme,
// the port, the host's form, the address policy and the write rule, then
// refuses a hop its exchange may not follow ([outsideBoundary],
// [codes.RedirectRefused]). It does not resolve, which would judge one answer
// and dial another: the socket takes the address verdict from the same policy
// value.
func (c *Conn) redirectPolicy(set *Settings) func(*http.Request, []*http.Request) error {
	ports := allowedPorts(set, c.web, c.apiBase)
	standard := !set.PrivateAddresses && !set.PlaintextHTTP
	policy := ssrf.NewURLPolicy(schemesOf(set)...)

	return func(req *http.Request, via []*http.Request) error {
		if fe := c.checkHop(req, via, set, ports, standard, policy); fe != nil {
			return fe
		}
		d := exchangeOf(req.Context())
		if why := outsideBoundary(req.URL, via[0].URL, &d); why != "" {
			return c.fail(opOf(via), codes.RedirectRefused, codes.KindUpstream, 0, own(why))
		}
		return nil
	}
}

// outsideBoundary is why its exchange may not follow hop, empty where it may:
// a row that follows none; userinfo, which net/http turns into Basic
// credentials the consumer never gave (go1.27.4 net/http/client.go:253-258); a
// query key the row does not declare, a forge's query credential or
// impersonation among them; a host outside ASCII ([asciiHost]); or an address
// off the exchange's origin and endpoint root under the one path comparison
// ([pathSegments]).
func outsideBoundary(hop, first *url.URL, d *declared) string {
	switch {
	case d.noRedirect:
		return "the request's row follows no redirect"
	case hop.User != nil:
		return "redirect hop carries userinfo"
	case !d.declares(hop.RawQuery):
		return "redirect hop carries a query key the request's row does not declare"
	case !asciiHost(hop):
		return "redirect hop's host is not in its ASCII (punycode) form"
	case originOf(hop) != originOf(first):
		return "redirect hop leaves the request's origin"
	case !d.under(hop):
		return "redirect hop leaves the request's endpoint root"
	}
	return ""
}

// checkHop is the per-hop verdict: the form checks, the address policy, and the
// method's refusals, in that order.
func (c *Conn) checkHop(req *http.Request, via []*http.Request, set *Settings, ports []uint16, standard bool, policy ssrf.URLPolicy) *Failure {
	if fe := c.checkHopForm(req, via, set, ports); fe != nil {
		return fe
	}
	// The standard URL validation is called only where this connection's address
	// policy IS the default public-only one, the single posture whose
	// unconditional refusals and the connection's own stance coincide.
	if standard {
		if fe := c.checkAddress(req, via, policy); fe != nil {
			return fe
		}
	}
	return c.checkHopMethod(req, via)
}

// checkHopForm is the half of the verdict taken on the hop's own shape: the hop cap,
// the host, the downgrade, the scheme and the port.
func (c *Conn) checkHopForm(req *http.Request, via []*http.Request, set *Settings, ports []uint16) *Failure {
	if len(via) > MaxRedirectHops {
		if c.counters.RedirectHopCapExceeded != nil {
			observe.Emit(req.Context(), func() { c.counters.RedirectHopCapExceeded(c.family) })
		}
		return c.fail(opOf(via), codes.RedirectHopCap, codes.KindUpstream, 0,
			own("redirect chain is over this library's hop cap of "+strconv.Itoa(MaxRedirectHops)))
	}
	if req.URL.Host == "" {
		return c.fail(opOf(via), codes.ConnectionInvalid, codes.KindUpstream, 0, own("redirect hop carries no host"))
	}
	previous := via[len(via)-1]
	if previous.URL.Scheme == schemeHTTPS && req.URL.Scheme == schemeHTTP {
		return c.fail(opOf(via), codes.PlaintextRefused, codes.KindUpstream, 0,
			own("redirect hop downgrades from https to http"))
	}
	if !allowedScheme(req.URL.Scheme, set) {
		return c.fail(opOf(via), codes.ConnectionInvalid, codes.KindUpstream, 0,
			own("redirect hop carries a scheme this connection does not permit"))
	}
	if !portAllowed(req.URL, ports) {
		if c.counters.RedirectPortRefused != nil {
			observe.Emit(req.Context(), func() { c.counters.RedirectPortRefused(c.family) })
		}
		return c.fail(opOf(via), codes.RedirectPortRefused, codes.KindUpstream, 0,
			own("redirect hop carries a port outside this connection's allowlist"))
	}
	return nil
}

// checkHopMethod refuses every hop a write is answered, whatever its status and
// wherever it points, so a write reaches the one target it addressed; and a hop
// net/http would send as a bodyless GET in place of the request's method
// (go1.27.4 net/http/client.go redirectBehavior), whose answer is not the
// request's.
func (c *Conn) checkHopMethod(req *http.Request, via []*http.Request) *Failure {
	if exchangeOf(req.Context()).kind == ExchangeWrite {
		fe := c.fail(opOf(via), codes.RepoRefStale, codes.KindMoved, 0,
			own("redirect answered to a write, which follows none: the repository moved, so address its new home"))
		fe.Moved = &Move{ForgeID: c.ForgeIDIn(req.URL.String())}
		return fe
	}
	if rewritten(via[len(via)-1].Method, req.Response.StatusCode) {
		return c.fail(opOf(via), codes.RedirectRefused, codes.KindUpstream, 0,
			own("redirect would resend the request as a bodyless GET"))
	}
	return nil
}

// checkAddress is the form half of the address verdict, taken at the hop. The
// verdict at the SOCKET is the same policy value inside the transport's control
// hook, which is why nothing resolves here: resolving would judge one answer and
// dial another.
func (c *Conn) checkAddress(req *http.Request, via []*http.Request, policy ssrf.URLPolicy) *Failure {
	err := policy.Validate(req.URL.String())
	if err == nil {
		return nil
	}
	kind := "unknown"
	if se, ok := errors.AsType[*ssrf.Error](err); ok {
		kind = strconv.Itoa(int(se.Kind))
	}
	if c.counters.AddressRefusal != nil {
		refused := own(kind)
		observe.Emit(req.Context(), func() { c.counters.AddressRefusal(c.family, refused) })
	}
	return c.fail(opOf(via), codes.PrivateAddressRefused, codes.KindUpstream, 0,
		own("redirect hop does not pass this connection's address policy"))
}

// rewritten reports whether net/http follows a hop of status by sending GET
// with no body in place of method.
func rewritten(method string, status int) bool {
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther:
		return method != http.MethodGet && method != http.MethodHead
	}
	return false
}

// originOf is scheme, host and port together, which is the comparison this policy
// makes: a hostname-only match is what Go's own default gets wrong.
func originOf(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = defaultPort(u.Scheme)
	}
	return u.Scheme + "://" + foldHost(u.Hostname()) + ":" + port
}

// asciiHost reports whether u's host is ASCII, the one form whose fold
// ([foldHost]) is the name Go dials: Go dials a non-ASCII name at its IDNA
// form, which a Unicode case fold need not match ("İ" lowercases to "i", but
// gİthub.com dials as xn--github-qyd.com), so a non-ASCII host could compare
// equal to one name and reach another.
func asciiHost(u *url.URL) bool {
	return ASCIIHost(u.Hostname())
}

// foldHost is host as an origin comparison reads it: an IP literal in its
// canonical form with its zone as written, since a zone names an interface
// case-sensitively, and a name with its ASCII letters lowercased, which is its
// DNS fold once [asciiHost] holds and leaves a non-ASCII name unequal to every
// ASCII one where it does not.
func foldHost(host string) string {
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.String()
	}
	return FoldASCII(host)
}

func defaultPort(scheme string) string {
	if scheme == schemeHTTP {
		return "80"
	}
	return "443"
}

func allowedScheme(scheme string, set *Settings) bool {
	if scheme == schemeHTTPS {
		return true
	}
	return scheme == schemeHTTP && set.PlaintextHTTP
}

func schemesOf(set *Settings) []string {
	if set.PlaintextHTTP {
		return []string{schemeHTTPS, schemeHTTP}
	}
	return []string{schemeHTTPS}
}

func portAllowed(u *url.URL, ports []uint16) bool {
	port := u.Port()
	if port == "" {
		port = defaultPort(u.Scheme)
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return false
	}
	return slices.Contains(ports, uint16(n))
}

// opOf names the operation a refused hop belongs to. The policy is not told, so
// the value is empty and the caller's own error carries the operation: a redirect
// refusal reaches the caller wrapped by the request that made it.
func opOf([]*http.Request) string { return "" }

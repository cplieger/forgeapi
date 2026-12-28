package transport

import (
	"context"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/go/masked"
)

// store is the connection to the host a forge keeps files on ([Options.StoreHost]),
// opened at its first read.
type store struct {
	open func() (*Conn, error)
	conn atomic.Pointer[Conn]
	host string
}

// newStore is the store of a connection opened with conn, set and opts, nil
// where its forge names none. The store's connection takes the proxy, the
// trust anchors, the address policy and the bounds, and nothing that is the
// forge's alone: no credential, header, client certificate, limit reading or
// rate-limit account.
func newStore(conn *Config, set *Settings, opts *Options) *store {
	if opts.StoreHost == "" {
		return nil
	}
	s := &store{host: opts.StoreHost}
	base := schemeHTTPS + "://" + s.host
	side := Config{
		WebBaseURL: base, APIBaseURL: base, CABytes: conn.CABytes,
		Proxy: conn.Proxy, ProxyUsername: conn.ProxyUsername, ProxyPassword: conn.ProxyPassword,
	}
	own := *set
	own.Credential, own.Anonymous, own.Mutations, own.ReadCacheBytes, own.RotationCursor = nil, false, false, 0, ""
	o := Options{
		Mapper: storeMapper, Clock: opts.Clock, Resolver: opts.Resolver, Family: opts.Family,
		FixedHosts: []string{s.host}, Credentialless: true,
	}
	s.open = sync.OnceValues(func() (*Conn, error) {
		c, err := Open(&side, &own, &o)
		if err == nil {
			s.conn.Store(c)
		}
		return c, err
	})
	return s
}

// storeMapper reads a store's refusal, which says nothing of a repository or
// an account: a 429 or a 5xx may pass, any other does not.
func storeMapper(_ string, status int, _ http.Header, _ Member) Verdict {
	if status == http.StatusTooManyRequests || status >= http.StatusInternalServerError {
		return Verdict{Kind: codes.KindTransient}
	}
	return Verdict{Kind: codes.KindUpstream}
}

// close releases the store's idle connections where a read opened it.
func (s *store) close() {
	if s == nil {
		return
	}
	if c := s.conn.Load(); c != nil {
		c.Close()
	}
}

// ReadStored is the file at address, which an answer of the forge named, read
// whole up to limit bytes from the host the forge keeps files on, with none
// of the connection's credentials and following no redirect. An address
// anywhere else is refused [codes.AnswerMismatch] with nothing sent.
func (c *Conn) ReadStored(ctx context.Context, op, address string, limit int64) ([]byte, error) {
	u, err := url.Parse(address)
	if c.store == nil || err != nil || u.Scheme != schemeHTTPS || u.Host != c.store.host || u.User != nil || u.Opaque != "" {
		return nil, c.refusal(ctx, &Request{Op: op, Method: http.MethodGet, Exchange: ExchangeRead},
			c.fail(op, codes.AnswerMismatch, codes.KindUpstream, 0, own("the answer names a file outside the host the forge keeps its files on")))
	}
	side, err := c.store.open()
	if err != nil {
		return nil, err
	}
	// The query signs the address, so whoever reads it can read the file.
	resp, err := side.Do(Call(ctx, op), &Request{
		Op: op, Method: http.MethodGet, AbsoluteURL: address, Accept: "*/*", Secrets: []masked.Secret{masked.NewSecret(u.RawQuery)},
		Exchange: ExchangeRead, Replay: ReplayNone, NoCredential: true, NoRedirect: true, Unconditional: true,
		RawAnswer: true, MaxBytes: limit,
	})
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

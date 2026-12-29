package transport

import (
	"context"
	"net/http"
	"net/url"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/go/core/masked"
)

// openStore is the connection to the host the forge of a connection opened
// with conn, set and opts keeps files on ([Options.StoreHost]), nil where it
// names none. It takes the proxy, the trust anchors, the address policy and
// the bounds, and nothing that is the forge's alone: no credential, header,
// client certificate, limit reading or rate-limit account.
func openStore(conn *Config, set *Settings, opts *Options) (*Conn, error) {
	if opts.StoreHost == "" {
		return nil, nil
	}
	base := schemeHTTPS + "://" + opts.StoreHost
	side := Config{
		WebBaseURL: base, APIBaseURL: base, CABytes: conn.CABytes,
		Proxy: conn.Proxy, ProxyUsername: conn.ProxyUsername, ProxyPassword: conn.ProxyPassword,
	}
	own := *set
	own.Credential, own.Anonymous, own.Mutations, own.ReadCacheBytes, own.RotationCursor = nil, false, false, 0, ""
	return Open(&side, &own, &Options{
		Mapper: storeMapper, Clock: opts.Clock, Resolver: opts.Resolver, Family: opts.Family,
		FixedHosts: []string{opts.StoreHost}, Credentialless: true,
	})
}

// storeMapper reads every refusal of a store as the forge's fault, never as
// word of a repository or an account; [Retryable] reads the status.
func storeMapper(string, int, http.Header, Member) Verdict {
	return Verdict{Kind: codes.KindUpstream}
}

// ReadStored is the file at address, which an answer of the forge named, read
// whole up to limit bytes from the host the forge keeps files on, with none
// of the connection's credentials and following no redirect. An address
// anywhere else is refused [codes.AnswerMismatch] with nothing sent.
func (c *Conn) ReadStored(ctx context.Context, op, address string, limit int64) ([]byte, error) {
	u, err := url.Parse(address)
	if c.store == nil || err != nil || u.Scheme != schemeHTTPS || u.Host != c.store.apiBase.Host || u.User != nil || u.Opaque != "" {
		return nil, c.refusal(ctx, &Request{Op: op, Method: http.MethodGet, Exchange: ExchangeRead},
			c.fail(op, codes.AnswerMismatch, codes.KindUpstream, 0, own("the answer names a file outside the host the forge keeps its files on")))
	}
	// The query signs the address, so whoever reads it can read the file.
	resp, err := c.store.Do(Call(ctx, op), &Request{
		Op: op, Method: http.MethodGet, AbsoluteURL: address, Accept: "*/*", Secrets: []masked.Secret{masked.NewSecret(u.RawQuery)},
		Exchange: ExchangeRead, Replay: ReplayNone, NoCredential: true, NoRedirect: true, Unconditional: true,
		RawAnswer: true, MaxBytes: limit,
	})
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

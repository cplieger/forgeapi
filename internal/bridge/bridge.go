// Package bridge converts the transport's values into the root's for the
// family packages, which answer the root's types from transport results.
package bridge

import (
	"errors"

	"github.com/cplieger/forgeapi/v4"
	"github.com/cplieger/forgeapi/v4/internal/link"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// Err is err as a caller receives it: a transport failure becomes its
// *forgeapi.Error, nil stays nil, and every other error passes unchanged.
func Err(err error) error {
	if f, ok := errors.AsType[*transport.Failure](err); ok && f == err {
		return link.ErrorOf(f)
	}
	return err
}

// Budget is the governor's state as the root publishes it.
func Budget(b *transport.Budget) forgeapi.BudgetState {
	var pools []forgeapi.PoolState //nolint:prealloc // nil where no pool was reported, as v3 answers
	for _, p := range b.Pools {
		pools = append(pools, forgeapi.PoolState{Reset: p.Reset, Name: p.Name, Remaining: p.Remaining, Limit: p.Limit})
	}
	return forgeapi.BudgetState{
		Remaining:      b.Remaining,
		Reset:          b.Reset,
		LastCost:       b.LastCost,
		RotationCursor: forgeapi.RotationCursor(b.RotationCursor),
		ReadCache:      forgeapi.ReadCacheState(b.ReadCache),
		Pools:          pools,
	}
}

// Repo is ref as the transport carries it.
func Repo(ref forgeapi.RepoRef) *transport.RepoRef {
	return &transport.RepoRef{ID: ref.ID, Family: transport.Product(ref.Family), Selector: ref.Selector, DisplayPath: ref.DisplayPath}
}

// Config is conn as the transport reaches it.
func Config(conn *forgeapi.Connection) *transport.Config {
	headers := make([]transport.Header, 0, len(conn.Headers))
	for _, h := range conn.Headers {
		headers = append(headers, transport.Header{Name: h.Name, Value: h.Value})
	}
	return &transport.Config{
		WebBaseURL:    conn.WebBaseURL,
		APIBaseURL:    conn.APIBaseURL,
		CABytes:       conn.CABytes,
		ClientCert:    conn.ClientCert,
		ClientKey:     conn.ClientKey,
		Proxy:         conn.Proxy,
		ProxyUsername: conn.ProxyUsername,
		ProxyPassword: conn.ProxyPassword,
		Headers:       headers,
	}
}

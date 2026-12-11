package forgeapi

import (
	"time"

	"github.com/cplieger/forgeapi/v3/internal/giteawire"
	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// linkCore is credentialCore behind link.Core's type. conn is a Connection
// and opts a []Option; any other is a bug in this module.
func linkCore(conn, opts any, cred transport.Credential, at link.CoreAt) (*transport.Conn, error) {
	c, okConn := conn.(Connection)
	o, okOpts := opts.([]Option)
	if !okConn || !okOpts {
		panic("forgeapi: link.Core takes a Connection and a []Option")
	}
	return credentialCore(&c, o, cred, at)
}

// credentialCore is [link.Core].
func credentialCore(conn *Connection, opts []Option, cred transport.Credential, at link.CoreAt) (*transport.Conn, error) {
	conn.snapshot()
	if conn.Credential != nil || conn.Anonymous {
		return nil, localError(CodeConnectionInvalid, "a credential's own connection sets neither Credential nor Anonymous")
	}
	if _, err := knownInstance(conn, opts); err != nil {
		return nil, err
	}
	if _, err := DestinationOf(*conn, opts...); err != nil {
		return nil, err
	}
	options := transport.Options{Clock: time.Now, Registry: accounts, FixedHosts: knownHosts, Credentialless: cred == nil}
	switch conn.Family {
	case FamilyGitHub:
		options.Mapper, options.Limit, options.DeriveAPIBase = githubMapper, githubwire.Limit, githubwire.APIRoot
		options.Family = transport.ProductGitHub
	case FamilyGitLab:
		options.Mapper, options.Refused, options.DeriveAPIBase = gitlabwire.Mapper, gitlabwire.Refused, gitlabwire.APIRoot
		options.PoolParent, options.Family = gitlabwire.ParentPool, transport.ProductGitLab
	case FamilyGitea:
		options.Mapper, options.DeriveAPIBase = giteawire.Mapper, giteawire.APIRoot
		options.Family = transport.ProductGitea
	default:
		return nil, localError(CodeConnectionInvalid, "a credential's own connection names its family")
	}
	settings := resolveOptions(conn, opts...)
	settings.Credential = cred
	cfg := configOf(conn)
	switch at {
	case link.CoreWeb:
		web, err := transport.CanonicalBase(conn.WebBaseURL, &settings)
		if err != nil {
			return nil, errOf(err)
		}
		cfg.APIBaseURL = web
	case link.CoreAPI:
	default:
		panic("forgeapi: link.Core takes CoreWeb or CoreAPI")
	}
	core, err := transport.Open(cfg, &settings, &options)
	if err != nil {
		return nil, errOf(err)
	}
	return core, nil
}

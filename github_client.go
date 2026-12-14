package forgeapi

import (
	"context"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// githubClient is the GitHub driver: github.com and Enterprise Server, served by the same code.
type githubClient struct { //nolint:govet // fieldalignment: the field order is this type's own reading order, the connection first and the flags it learns about its instance after, and no value of it is allocated per request
	core *transport.Conn
	// documentURL is where this connection's documents are posted, derived once
	// from the API root: this product serves them beside the REST routes rather
	// than under them.
	documentURL string
	// uploadRoot is where this connection sends a release asset's bytes,
	// derived once as documentURL is; an upload_url an answer names is
	// compared against it and never followed.
	uploadRoot string
	caps       *ConnectionCaps
	grant      *githubHeldGrant
	// credential is the source the transport asks for each token, which
	// [Account.Credential] reads the token's kind from.
	credential transport.Credential
	// witness records that a response on this connection named this product,
	// which is the cheapest family evidence and rides traffic already sent.
	witness bool
	// pinGate is held while the versions read runs, so one connection reads it
	// once however many first calls arrive together; pinRead is set under it.
	pinGate  chan struct{}
	pinRead  bool
	versions *versionHolder
	// dotcom is whether the API base is github.com's, whose schema alone
	// defines a pull request's stack and whose merge is asynchronous.
	dotcom bool
	now    func() time.Time
	mu     sync.Mutex
}

// githubNew builds the driver on the real clock; [Open] states its refusals.
func githubNew(conn *Connection, opts ...Option) (*githubClient, error) {
	return githubOpen(conn, time.Now, opts...)
}

// githubOpen is New with the governor's clock stated rather than taken, which a test
// of a hold or a version window needs and no option may carry. Every consumer
// reaches this through New, on the real clock.
func githubOpen(conn *Connection, clock func() time.Time, opts ...Option) (*githubClient, error) {
	settings := resolveOptions(conn, opts...)
	credential, err := adapt(conn, opts, transport.ProductGitHub)
	if err != nil {
		return nil, err
	}
	settings.Credential = credential
	core, err := transport.Open(configOf(conn), &settings, &transport.Options{
		Mapper:        githubMapper,
		Limit:         githubwire.Limit,
		DeriveAPIBase: githubwire.APIRoot,
		Clock:         clock,
		Registry:      accounts,
		Family:        transport.ProductGitHub,
		FixedHosts:    knownHosts,
		MessageClass:  githubwire.MessageClass,
		Witness:       witnessOf(conn, FamilyGitHub, githubHeaderRequestID),
		// A not-modified answer to an authorized conditional request bills
		// nothing here, which the transport checks per request:
		// spec.Revalidations owns the fact.
		FreeNotModified: true,
	})
	if err != nil {
		return nil, errOf(err)
	}
	c := &githubClient{
		core: core, credential: credential, documentURL: githubwire.DocumentURL(core.APIBase()),
		uploadRoot: githubwire.UploadRoot(core.WebBase(), core.APIBase()), pinGate: make(chan struct{}, 1),
		dotcom: githubwire.IsDotcom(core.APIBase()), now: clock,
	}
	c.versions = newVersionHolder(core, clock, c.readVersion)
	return c, nil
}

func (c *githubClient) holder() *versionHolder { return c.versions }

// edition is the document of this connection's schema: dotcom on
// github.com, enterprise on GHES.
func (c *githubClient) edition(dotcom, enterprise githubwire.Document) githubwire.Document {
	if c.dotcom {
		return dotcom
	}
	return enterprise
}

// readVersion is the version read, GET /meta's installed_version.
func (c *githubClient) readVersion(ctx context.Context) (versionAnswer, error) {
	op := spec.VersionRead
	ctx = call(ctx, c.core, op, op)
	var meta githubwire.RestMeta
	resp, err := c.rawJSON(ctx, op, "GET /meta", "/meta", nil, &meta)
	return versionAnswer{resp: resp, raw: meta.InstalledVersion, shown: resp.Quote(meta.InstalledVersion).String()}, err
}

// noteResponse records what a response tells this connection for free: that this
// product answered, the family witness, and an announced window closing, counted
// because the remedy is moving the pin in a release. The version an answer came
// under is read per response by the error mapping, not held here.
func (c *githubClient) noteResponse(resp *transport.Response) {
	if resp == nil || resp.Header == nil {
		return
	}
	if resp.Header.Get(githubHeaderSunset) != "" {
		if counters := c.core.Counters(); counters.SunsetSeen != nil {
			counters.SunsetSeen(transport.ProductGitHub)
		}
	}
	if resp.Header.Get(githubHeaderRequestID) == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.witness = true
}

// sawWitness reports whether a response on this connection has named this product,
// which is the cheapest family evidence and the reason the connection read can answer
// at no request on a connection that has already been used.
func (c *githubClient) sawWitness() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.witness
}

func (c *githubClient) wire() *transport.Conn { return c.core }

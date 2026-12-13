package forgeapi

import (
	"context"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// gitlabClient is the GitLab driver.
type gitlabClient struct {
	core     *transport.Conn
	caps     *ConnectionCaps
	versions *versionHolder
	// refused is the evidence of the latest request on this connection the
	// instance refused for a permission or scope the credential lacks, nil while
	// none has been.
	refused *Evidence
	token   *gitlabHeldToken
	// credential is the source the transport asks for each token, whose
	// prefix tells whether Whoami reads the token route.
	credential transport.Credential
	// documentURL is where documents are posted, beside the API root; empty
	// for a root not ending in /api/v4, refused once the family is witnessed.
	documentURL string
	// account is the token's own user id, zero until an identity read
	// answered it.
	account int64
	mu      sync.Mutex
	// dotcom is whether the API base is gitlab.com's, which runs GitLab's
	// newest release on Enterprise Edition and serves no version floor.
	dotcom bool
}

// gitlabNew builds the driver on the real clock; [Open] states its refusals.
func gitlabNew(conn *Connection, opts ...Option) (*gitlabClient, error) {
	return gitlabOpen(conn, time.Now, opts...)
}

// gitlabOpen is New with the governor's clock stated rather than taken, which is what a
// test of the rolling interval needs and no option may carry. Every consumer
// reaches this through New, on the real clock.
func gitlabOpen(conn *Connection, clock func() time.Time, opts ...Option) (*gitlabClient, error) {
	settings := resolveOptions(conn, opts...)
	credential, err := adapt(conn, opts, transport.ProductGitLab)
	if err != nil {
		return nil, err
	}
	settings.Credential = credential
	core, err := transport.Open(configOf(conn), &settings, &transport.Options{
		Mapper:        gitlabwire.Mapper,
		Refused:       gitlabwire.Refused,
		PoolParent:    gitlabwire.ParentPool,
		DeriveAPIBase: gitlabwire.APIRoot,
		Clock:         clock,
		Registry:      accounts,
		Family:        transport.ProductGitLab,
		FixedHosts:    knownHosts,
		Witness:       witnessOf(conn, FamilyGitLab, gitlabHeaderMeta),
	})
	if err != nil {
		return nil, errOf(err)
	}
	document, ok := gitlabwire.DocumentURL(core.APIBase())
	if !ok && conn.Family == FamilyGitLab {
		core.Close()
		return nil, errGitLabRoot()
	}
	c := &gitlabClient{core: core, credential: credential, documentURL: document, dotcom: transport.EqualASCIIFold(core.APIBase().Hostname(), "gitlab.com")}
	c.versions = newVersionHolder(core, clock, c.readVersion)
	return c, nil
}

func (c *gitlabClient) holder() *versionHolder { return c.versions }

// readVersion is the version read, GET /metadata's version.
func (c *gitlabClient) readVersion(ctx context.Context) (versionAnswer, error) {
	op := spec.VersionRead
	ctx = call(ctx, c.core, op, op)
	var meta gitlabwire.RestMetadata
	resp, err := c.readJSON(ctx, op, "GET /metadata", []transport.Part{transport.Literal("/metadata")}, &meta)
	return versionAnswer{resp: resp, raw: meta.Version, shown: resp.Quote(meta.Version).String()}, err
}

// errGitLabRoot refuses a GitLab API base whose path does not end in /api/v4:
// it names no document endpoint, and one guessed elsewhere would carry the
// source's token off the API authority.
func errGitLabRoot() *Error {
	return localError(CodeConnectionInvalid, "a GitLab API base URL must end in /api/v4, beside which GitLab serves /api/graphql")
}

// rememberRefusal records a request the instance refused for a permission or scope
// the credential lacks, naming the operation and the labels of what is missing
// ([transport.Conn.Needed]).
func (c *gitlabClient) rememberRefusal(fe *transport.Failure) {
	detail := fe.Op + " was refused for a permission the credential lacks"
	if len(fe.Needs) > 0 {
		detail += ": " + transport.Labels(fe.Needs)
	}
	ev := &Evidence{Source: EvidenceResponseBody, Detail: detail}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refused = ev
}

// heldRefusal is the evidence of the latest scope refusal on this connection, with
// false while none has been.
func (c *gitlabClient) heldRefusal() (Evidence, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.refused == nil {
		return Evidence{}, false
	}
	return *c.refused, true
}

func (c *gitlabClient) wire() *transport.Conn { return c.core }

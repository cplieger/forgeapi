package forgeapi

import (
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v4/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// gitlabClient is the GitLab driver.
type gitlabClient struct {
	core *transport.Conn
	caps *ConnectionCaps
	// refused is the evidence of the latest request on this connection the
	// instance refused for a permission or scope the credential lacks, nil while
	// none has been.
	refused *Evidence
	// documentURL is where documents are posted, beside the API root; empty
	// for a root not ending in /api/v4, refused once the family is witnessed.
	documentURL string
	mu          sync.Mutex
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
	settings.Credential = adapt(conn.Credential, transport.ProductGitLab)
	core, err := transport.Open(configOf(conn), &settings, &transport.Options{
		Mapper:        gitlabwire.Mapper,
		PoolParent:    gitlabwire.ParentPool,
		DeriveAPIBase: gitlabwire.APIRoot,
		Clock:         clock,
		Registry:      accounts,
		Family:        transport.ProductGitLab,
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
	return &gitlabClient{core: core, documentURL: document}, nil
}

// errGitLabRoot refuses a GitLab API base whose path does not end in /api/v4:
// it names no document endpoint, and one guessed elsewhere would carry the
// source's token off the API authority.
func errGitLabRoot() *Error {
	return localError(CodeConnectionInvalid, "a GitLab API base URL must end in /api/v4, beside which GitLab serves /api/graphql")
}

// rememberRefusal records a request the instance refused for a permission or scope
// the credential lacks, naming the operation and the instance's own text of what is
// missing, which arrives sanitized and bounded on the error.
func (c *gitlabClient) rememberRefusal(fe *transport.Failure) {
	ev := &Evidence{
		Source: EvidenceResponseBody,
		Detail: fe.Op + " was refused for a permission the credential lacks: " + fe.Message.String(),
	}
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

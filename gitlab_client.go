package forgeapi

import (
	"net/url"
	"strings"
	"sync"
	"time"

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
	mu      sync.Mutex
}

// gitlabNew builds the driver on the real clock; [Open] states its refusals.
func gitlabNew(conn *Connection, opts ...Option) (*gitlabClient, error) {
	return gitlabOpen(conn, time.Now, opts...)
}

// gitlabOpen is New with the governor's clock stated rather than taken, which is what a
// test of the rolling interval needs and no option may carry. Every consumer
// reaches this through New, on the real clock.
func gitlabOpen(conn *Connection, clock func() time.Time, opts ...Option) (*gitlabClient, error) {
	settings := resolveOptions(opts...)
	core, err := transport.Open(configOf(conn), &settings, &transport.Options{
		Mapper:        gitlabMapper,
		PoolParent:    gitlabParentPool,
		DeriveAPIBase: gitlabDeriveAPIBase,
		Clock:         clock,
		Family:        transport.ProductGitLab,
	})
	if err != nil {
		return nil, errOf(err)
	}
	return &gitlabClient{core: core}, nil
}

// gitlabDeriveAPIBase is this product's API root under the web base, used where the
// connection names no API base of its own.
func gitlabDeriveAPIBase(web *url.URL) string {
	return strings.TrimSuffix(web.String(), "/") + "/api/v4"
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

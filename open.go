package forgeapi

import (
	"context"
	"errors"
	"slices"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// Open builds conn's client, refusing with nothing sent what [Connection.Anonymous],
// [CredKindAppInstallation], [CredKindAppJWT] and [BoundSource] state. A pinned [Connection.Family] or
// a known [Instance] skips detection, the Gitea family and [Codeberg] then held to
// their witness exchange ([CodeFamilyMismatch]); otherwise Open asks GitLab, GitHub,
// then the Gitea family (at most 2, 3 and 6 requests) and answers the first
// established or [CodeFamilyUndetected]. [Client.Caps] answers what these reads held.
//
// Per forge:
//
//	GitHub   GET /meta, whose X-GitHub-Request-Id header names the family on every answer including a refusal, then GET /versions, which settles whether this instance serves the version this family pins, both held with the client, 0 to 2 requests
//	GitLab   GET /api/v4/metadata, whose X-Gitlab-Meta header names the family on every answer including a refusal, held with the client, 0 to 1 request
//	Gitea    neither X-Gitea-Version nor X-Forgejo-Version, which neither product sends, so GET /api/v1/version, whose body separates the two, then, for the product, GET /api/forgejo/v1/version, which Gitea answers 404, where the connection names the family, or GET /swagger.v1.json, whose title names it, where it does not; then GET /api/v1/settings/api, whose max_response_items every page-numbered list asks for at most, all held with the client, 0 to 3 requests
//	Forgejo  neither X-Gitea-Version nor X-Forgejo-Version, which neither product sends, so GET /api/v1/version, whose body's +gitea- mark separates the two, then GET /api/v1/settings/api, whose max_response_items every page-numbered list asks for at most, all held with the client; only where the body carries no mark, between them, GET /api/forgejo/v1/version, whose release names the product, where the connection names the family, or GET /swagger.v1.json, for the product its title names, and that route after the document's 404, where it does not, 0 to 4 requests
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	Open  GitHub core, estimate 1, 1 point, served anonymously; GitLab throttle_authenticated_api, estimate 1, served anonymously; Gitea service, estimate 1, served anonymously; Forgejo service, estimate 1, served anonymously
//
// GitHub departs from the normalized contract:
//
//	Support(CapRerunChecks)  cannot supply  no wire field: per repository
//
// Forgejo departs from the normalized contract:
//
//	Support(CapRerunChecks), before 17  cannot supply  no: Forgejo serves no re-run verb before 17, which its version settles, so RerunScope is unknown
//	RerunScope(), from 17               cannot supply  RerunScopeWholeRun: Forgejo serves the whole-run re-run and no failed-jobs route, which its version settles
func Open(ctx context.Context, conn Connection, opts ...Option) (*Client, error) { //nolint:gocritic // hugeParam: the connection record is the published signature's own parameter
	conn.snapshot()
	instance, err := knownInstance(&conn, opts)
	if err != nil {
		return nil, err
	}
	if err := checkAppSource(&conn, opts); err != nil {
		return nil, err
	}
	if err := checkBound(&conn, opts); err != nil {
		return nil, err
	}
	if conn.Family != FamilyUnknown {
		return openPinned(ctx, &conn, instance, opts)
	}
	return walkFamilies(ctx, &conn, opts)
}

// walkFamilies asks each family's connection read in turn and answers the first
// family it establishes, or the failure that ends the walk.
func walkFamilies(ctx context.Context, conn *Connection, opts []Option) (*Client, error) {
	var refused error
	for i, candidate := range detection {
		asked := ctx
		if i+1 < len(detection) {
			asked = transport.Asking(ctx, otherFamily)
		}
		client, last, err := tryFamily(asked, conn, opts, candidate.open)
		if last {
			return client, err
		}
		refused = err
	}
	return nil, undetected(refused, conn.Anonymous)
}

// otherFamily is what [walkFamilies] goes on from without a warning: a route the
// instance does not serve, and a family it does not carry the witness of.
func otherFamily(kind codes.Kind, code string, at *transport.Response) bool {
	return code == CodeFamilyUndetected || transport.NotFound(kind, code, at)
}

// tryFamily asks the connection read of the family open builds, answering last true where the
// walk ends on it: a client, the caller's context ending, or a failure no later
// family's read may stand in for.
func tryFamily(ctx context.Context, conn *Connection, opts []Option, open func(*Connection, []Option) (driver, error)) (client *Client, last bool, err error) {
	d, err := open(conn, opts)
	if err != nil {
		return nil, true, err
	}
	client = &Client{d: d}
	rctx, watch := transport.WatchUnsent(ctx, nil)
	caps, err := d.connectionCaps(rctx)
	err = client.errOf(err)
	// The caller's context, not the error: a read that outlived its own operation
	// deadline answers the same sentinel, and is that family's absence once
	// its request was written.
	if ctxErr := ctx.Err(); ctxErr != nil {
		client.Close()
		return nil, true, ctxErr
	}
	if err == nil {
		return client, true, nil
	}
	client.Close()
	switch {
	case endsDetection(err) || caps.Product != ProductUnknown:
		return nil, true, err
	case watch.Ended() && errors.Is(err, context.DeadlineExceeded):
		return nil, true, context.DeadlineExceeded
	}
	return nil, false, err
}

// snapshot gives c its own copy of every slice it shares with the caller, so a
// slice the caller edits after the call changes neither what each family's
// constructor reads nor what is sent. A masked.Secret is immutable.
func (c *Connection) snapshot() {
	c.CABytes = slices.Clone(c.CABytes)
	c.ClientCert = slices.Clone(c.ClientCert)
	c.Headers = slices.Clone(c.Headers)
}

// openPinned builds the client of the family conn names, on instance. The
// Gitea family's answers carry no witness header, so its client is held to
// its witness exchange before Open answers it.
func openPinned(ctx context.Context, conn *Connection, instance Instance, opts []Option) (*Client, error) {
	for _, candidate := range detection {
		if candidate.family != conn.Family {
			continue
		}
		d, err := candidate.open(conn, opts)
		if err != nil {
			return nil, err
		}
		client := &Client{d: d, instance: instance}
		if g, ok := d.(*giteaClient); ok {
			want := ProductUnknown
			if instance == Codeberg {
				want = ProductForgejo
			}
			if err := g.witness(ctx, want); err != nil {
				client.Close()
				return nil, client.errOf(err)
			}
		}
		return client, nil
	}
	return nil, localError(CodeConnectionInvalid, "the connection names a family this library does not serve")
}

// detection is the order families are asked in: the header precedence, GitLab's
// before GitHub's, then the Gitea family's version body.
var detection = [...]struct {
	open   func(*Connection, []Option) (driver, error)
	family Family
}{
	{open: constructor(gitlabNew), family: FamilyGitLab},
	{open: constructor(githubNew), family: FamilyGitHub},
	{open: constructor(giteaNew), family: FamilyGitea},
}

// constructor adapts one family's constructor to [detection].
// A failed build answers a nil driver, never a non-nil one holding a nil pointer.
func constructor[D driver](build func(*Connection, ...Option) (D, error)) func(*Connection, []Option) (driver, error) {
	return func(conn *Connection, opts []Option) (driver, error) {
		d, err := build(conn, opts...)
		if err != nil {
			return nil, err
		}
		return d, nil
	}
}

// undetected turns a failed detection into the one code a consumer's connect
// dialog branches on. It carries the real status, because this refusal DID make a
// request and identified no family, which is what separates it from the local
// group where nothing was sent. Detection's reads are a client's, so it
// carries that client's posture, anonymous.
func undetected(err error, anonymous bool) error {
	if err == context.DeadlineExceeded || err == context.Canceled {
		// The caller's context is alive here, so the last family's read outlived its own
		// operation deadline: no family answered, and no answer carried a status. A
		// hook's own deadline rides in Refusal beside the answer it refused to retry,
		// so only the bare sentinel is matched.
		return errorOf(&transport.Failure{
			Op:        "Open",
			Code:      CodeFamilyUndetected,
			Anonymous: anonymous,
			Kind:      codes.KindTransient,
			Retryable: transport.Retryable(codes.KindTransient, 0),
			Message:   transport.Own("no family established: the last family's connection read outlived its operation deadline"),
		}, nil)
	}
	fe, ok := errors.AsType[*Error](err)
	if !ok || fe.origin == nil {
		return err
	}
	o := fe.origin
	return errorOf(&transport.Failure{
		Op:         o.Op,
		Code:       CodeFamilyUndetected,
		Status:     o.Status,
		Anonymous:  anonymous,
		Kind:       o.Kind,
		Retryable:  transport.Retryable(o.Kind, o.Status),
		Message:    o.Message,
		RetryAfter: o.RetryAfter,
		Pool:       o.Pool,
		Remaining:  o.Remaining,
		Reset:      o.Reset,
		Secondary:  o.Secondary,
		DiagID:     o.DiagID,
		Refusal:    o.Refusal,
	}, nil)
}

// endsDetection reports a failure no later family's read may stand in for: an
// attempt the hook refused, a proxy's refusal, a hold this library made or the
// credential source's failure, none of which says anything of the instance's
// family; a body the bounded decode refused; and a failure before any of the
// request reached the instance, which every family's read would meet the same
// way.
func endsDetection(err error) bool {
	fe, ok := errors.AsType[*Error](err)
	return ok && (fe.Code == CodeAttemptRefused || fe.Code == CodeProxyRefused ||
		fe.Kind == KindDeferred || fe.Source || fe.origin != nil && (fe.origin.BodyRefused || fe.origin.Unsent))
}

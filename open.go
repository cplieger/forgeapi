package forgeapi

import (
	"context"
	"errors"
	"slices"

	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// Open builds conn's client, refusing with nothing sent what [Connection.Anonymous],
// [CredKindAppInstallation] and [BoundSource] state. A pinned [Connection.Family] or
// a known [Instance] skips detection, the Gitea family and [Codeberg] then held to
// their witness exchange ([CodeFamilyMismatch]); otherwise Open asks GitLab, GitHub,
// then the Gitea family (at most 2, 3 and 5 requests) and answers the first
// established or [CodeFamilyUndetected].
//
//nolint:gocritic // hugeParam: the connection record is the published signature's own parameter
func Open(ctx context.Context, conn Connection, opts ...Option) (*Client, error) {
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
	var refused error
	for _, candidate := range detection {
		d, err := candidate.open(&conn, opts)
		if err != nil {
			return nil, err
		}
		client := &Client{d: d}
		caps, err := client.ConnectionCaps(ctx)
		// The caller's context, not the error: a read that outlived its own operation
		// deadline answers the same sentinel and is that family's absence.
		if ctxErr := ctx.Err(); ctxErr != nil {
			client.Close()
			return nil, ctxErr
		}
		if err == nil {
			return client, nil
		}
		client.Close()
		if refusedOrDeferred(err) || caps.Product != ProductUnknown {
			return nil, err
		}
		refused = err
	}
	return nil, undetected(refused)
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
				return nil, errOf(err)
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
// group where nothing was sent.
func undetected(err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		// The caller's context is alive here, so the last family's read outlived its own
		// operation deadline: no family answered, and no answer carried a status.
		return errorOf(&transport.Failure{
			Op:        "ConnectionCaps",
			Code:      CodeFamilyUndetected,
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
		Kind:       o.Kind,
		Retryable:  transport.Retryable(o.Kind, o.Status),
		Message:    o.Message,
		RetryAfter: o.RetryAfter,
		Pool:       o.Pool,
		Remaining:  o.Remaining,
		Reset:      o.Reset,
		Secondary:  o.Secondary,
		DiagID:     o.DiagID,
	}, nil)
}

// refusedOrDeferred reports an attempt the hook refused or a read the governor
// deferred, which says nothing of the instance's family, or a body the bounded
// decode refused, which no later family's read may stand in for.
func refusedOrDeferred(err error) bool {
	fe, ok := errors.AsType[*Error](err)
	return ok && (fe.Code == CodeAttemptRefused || fe.Kind == KindRateLimited && fe.Status == 0 ||
		fe.origin != nil && fe.origin.BodyRefused)
}

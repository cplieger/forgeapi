package gitcred

import (
	"context"
	"io"
	"reflect"
	"strings"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/transport"
	"github.com/cplieger/go/masked"
)

// tokenSource is a [NewTokenHelper] helper's one connection: the web base it
// owns, the family that names git's username, and the source of its token,
// held to the connection's destination digest.
type tokenSource struct {
	src         forgeapi.Acquirer
	destination string
	base        base
	family      forgeapi.Family
}

// NewTokenHelper builds a helper that answers git for conn's origin and path
// alone, with the token src acquires at each get, for an app that holds its
// token in a creds source rather than a store a helper process reads. It
// validates without acquiring a token, reading the logger and the counters
// from opts and the destination from conn under opts.
//
// It answers [forgeapi.CodeConnectionInvalid] for an anonymous connection, a
// family other than [forgeapi.FamilyGitHub] or [forgeapi.FamilyGitLab]
// (Gitea and Forgejo take the account's login as git's username, which a
// source does not carry), a web base URL no remote can match, and a src bound
// to another destination; [forgeapi.CodeRequestInvalid] for a nil src and for
// one of kind [forgeapi.CredKindAppJWT], which authenticates to the API alone;
// and [forgeapi.DestinationOf]'s own refusal of conn.
//
// A get hands git the token only from creds' own acquisition, minted for
// conn's destination and not a GitHub App's JWT; any other acquisition, or a
// source that fails, is declined with quit=1 and counted by reason. An erase
// acquires nothing and writes nothing.
//
//nolint:gocritic // hugeParam: the connection record is the published signature's own parameter, as DestinationOf takes it
func NewTokenHelper(conn forgeapi.Connection, src forgeapi.Acquirer, opts ...forgeapi.Option) (*Helper, error) {
	switch {
	case isNil(src):
		return nil, requestInvalid("no credential source was given")
	case kindOf(src) == forgeapi.CredKindAppJWT:
		return nil, requestInvalid("the source holds a GitHub App's own JWT, which authenticates to the API alone, never to git")
	case conn.Anonymous:
		return nil, connectionInvalid("an anonymous connection holds no token to hand git")
	case conn.Family != forgeapi.FamilyGitHub && conn.Family != forgeapi.FamilyGitLab:
		return nil, connectionInvalid("the token helper serves a connection pinned to GitHub or GitLab: Gitea and Forgejo take the account's login as the git username, which a source does not carry")
	}
	d, err := forgeapi.DestinationOf(conn, opts...)
	if err != nil {
		return nil, err
	}
	b, ok := baseOf(d.Web())
	if !ok || !b.served {
		return nil, connectionInvalid("the web base URL names no origin and path a git remote can match")
	}
	if bound, ok := src.(forgeapi.BoundSource); ok && bound.Destination() != d {
		return nil, connectionInvalid("the credential source is bound to another destination than this connection")
	}
	sum := d.Digest()
	logger, counters := link.Observers(opts)
	return &Helper{logger: logger, counters: counters, token: &tokenSource{
		src: src, destination: string(sum[:]), base: b, family: conn.Family,
	}}, nil
}

// isNil reports whether src is nil, or a nil value of a type that can hold
// one.
func isNil(src forgeapi.Acquirer) bool {
	if src == nil {
		return true
	}
	switch v := reflect.ValueOf(src); v.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan, reflect.Interface:
		return v.IsNil()
	}
	return false
}

// kindOf is the kind src reports where it is a [forgeapi.CredentialSource].
func kindOf(src forgeapi.Acquirer) forgeapi.CredKind {
	if c, ok := src.(forgeapi.CredentialSource); ok {
		return c.Kind()
	}
	return forgeapi.CredKindUnknown
}

// tokenGet answers a get for r from the token source: its base owns r as a
// store record's would, and the token is acquired only for a remote it owns.
func (h *Helper) tokenGet(ctx context.Context, r *remote, out, diag io.Writer) error {
	t := h.token
	b := &t.base
	switch {
	case b.origin != r.origin:
		return h.decline(reasonUnownedOrigin, "", nil, nil)
	case !r.hasPath && b.scoped():
		h.logger.WarnContext(ctx, "forgeapi git credential needs the repository path", "instance", b.instance)
		return h.decline(reasonPathRequired, pathLine(b.instance), out, diag)
	case !b.covers(r):
		return h.decline(reasonUnownedOrigin, "", nil, nil)
	}
	token, reason, err := t.acquire(ctx)
	if err != nil {
		return err
	}
	if reason != "" {
		id := transport.DiagID()
		h.logger.WarnContext(ctx, "forgeapi git credential declined",
			"family", t.family.String(), "instance", b.instance, "reason", reason, "diag_id", id)
		return h.decline(reason, tokenLine(reason, b.instance, id), out, diag)
	}
	username := usernameGitHub
	if t.family == forgeapi.FamilyGitLab {
		username = usernameGitLab
	}
	if _, err := io.WriteString(out, "username="+username+"\npassword="+token.Reveal()+"\n"); err != nil {
		return errAnswerUnwritten
	}
	return nil
}

// acquire is the token t's source answers for git, or the reason it is not
// handed over: the source failed, the acquisition is not creds' own or holds
// no token git can carry, it is a GitHub App's JWT, or it was minted for
// another destination. It fails only where ctx is done.
func (t *tokenSource) acquire(ctx context.Context) (token masked.Secret, reason string, err error) {
	got, err := t.src.Acquire(ctx)
	switch {
	case ctx.Err() != nil:
		return masked.Secret{}, "", ctx.Err()
	case err != nil:
		return masked.Secret{}, reasonSourceFailed, nil
	case !link.Sealed(got):
		return masked.Secret{}, reasonReconnectRequired, nil
	case link.IsAppJWT(got):
		return masked.Secret{}, reasonAppJWT, nil
	case got.Facts().Destination != t.destination:
		return masked.Secret{}, reasonOtherDestination, nil
	}
	// A newline would write further attributes, a url among them, which git
	// reads as the credential's origin.
	if token = got.Token(); token.IsZero() || strings.ContainsAny(token.Reveal(), "\n\x00") {
		return masked.Secret{}, reasonReconnectRequired, nil
	}
	return token, "", nil
}

// tokenErase counts an erase for a remote the token source owns, by its
// family. It acquires nothing and writes nothing: the source keeps its token.
func (h *Helper) tokenErase(ctx context.Context, r *remote) error {
	t := h.token
	if !t.base.covers(r) {
		return nil
	}
	if h.counters.HelperErase != nil {
		h.counters.HelperErase(transport.Product(t.family))
	}
	h.logger.InfoContext(ctx, "forgeapi git credential erase kept the token",
		"family", t.family.String(), "instance", t.base.instance)
	return nil
}

// tokenLine is what a person reads when the token source's get is declined,
// naming what was refused and what fixes it.
func tokenLine(reason, instance, id string) string {
	switch reason {
	case reasonSourceFailed:
		return "git credential helper: the credential source for " + instance +
			" answered no token (diag_id " + id + "), so none was handed to git"
	case reasonAppJWT:
		return "git credential helper: the credential source for " + instance +
			" holds a GitHub App's own JWT, which authenticates to the API alone, so it was not handed to git"
	case reasonOtherDestination:
		return "git credential helper: the token the source answered is for another connection than " + instance +
			", so it was not handed to git"
	}
	return "git credential helper: the credential source for " + instance +
		" answered no token git can use, so none was handed to git; connect it again"
}

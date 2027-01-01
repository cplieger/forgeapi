package gitcred

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// The decline reasons [forgeapi.Counters.HelperDecline] reports, a closed set.
const (
	reasonUnownedOrigin     = "unowned_origin"
	reasonInputInvalid      = "input_invalid"
	reasonPathRequired      = "path_required"
	reasonAmbiguousOwner    = "ambiguous_owner"
	reasonReconnectRequired = "reconnect_required"
	reasonUnavailable       = "unavailable"
	reasonNoAccount         = "no_account"
	reasonStoreUnreadable   = "store_unreadable"
)

// The usernames GitHub and GitLab are answered with. GitHub takes any username
// beside a token; GitLab documents oauth2 for an OAuth token in a git URL.
const (
	usernameGitHub = "x-access-token"
	usernameGitLab = "oauth2"
)

var (
	errAnswerUnwritten = errors.New("gitcred: the credential could not be written to git")
	errDiagUnwritten   = errors.New("gitcred: the decline could not be written to the diagnostic stream")
)

// Helper answers git's credential-helper protocol from an app's connections
// and is safe for concurrent use. A get's owner is the source whose web base
// has the remote's scheme, host and effective port and the longest path the
// remote's path starts with. It is decided before any credential is read, so
// one that cannot be used is declined and never replaced by another's.
type Helper struct {
	// PassOn lets git ask its next helper, or the person, where the owner's
	// credential needs a new sign-in or names no account. git's other helpers
	// may hold another account for the same remote. Without it a declined
	// remote is asked of nobody else. Set it before the first Serve.
	PassOn   bool
	sources  func(ctx context.Context) ([]*creds.StoredSource, error)
	logger   *slog.Logger
	counters transport.Counters
}

// New builds the helper over sources, which answers the source of every
// connection of the app at each call, one with no usable credential included:
// where it leaves one out, a wider connection's token goes to that one's
// address, so it answers an error for one it cannot build. New reads the logger and the counters from opts; every other option
// is ignored. sources must not be nil.
func New(sources func(ctx context.Context) ([]*creds.StoredSource, error), opts ...forgeapi.Option) *Helper {
	logger, counters := link.Observers(opts)
	return &Helper{sources: sources, logger: logger, counters: counters}
}

// Serve answers one git invocation: action is git's operation argument, in its
// attribute block, out what git reads back, diag one line for a person. A get
// answers username, password and, where the token expires, password_expiry_utc;
// a token that is due is refreshed first. Where ctx ends meanwhile, the get is
// declined.
// A decline writes no password, is counted through
// [forgeapi.Counters.HelperDecline] and writes quit=1 unless the input was
// refused, no connection owns the remote or [Helper.PassOn] says so. An erase is
// counted through [forgeapi.Counters.HelperErase]. Serve fails only where in
// exceeds 64 KiB or cannot be read, ctx is done, or a write to out or diag fails.
func (h *Helper) Serve(ctx context.Context, action string, in io.Reader, out, diag io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch action {
	case "get":
		attrs, err := readAttributes(in)
		if err != nil {
			return err
		}
		return h.get(ctx, attrs, out, diag)
	case "erase":
		attrs, err := readAttributes(in)
		if err != nil {
			return err
		}
		return h.erase(ctx, attrs)
	}
	return nil
}

func (h *Helper) get(ctx context.Context, attrs attributes, out, diag io.Writer) error {
	r, refused := remoteOf(attrs)
	if refused != "" {
		h.logger.WarnContext(ctx, "gitcred.input.refused", "attribute", refused)
		return h.decline(reasonInputInvalid, inputLine(refused), nil, diag)
	}
	sources, err := h.sources(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		id := transport.DiagID()
		h.logger.WarnContext(ctx, "gitcred.connections.unread",
			"code", forgeapi.CodeStoreFailed, "diag_id", id)
		return h.decline(reasonStoreUnreadable, unreadableLine(id), out, diag)
	}
	o := ownerOf(sources, &r)
	switch o.reason {
	case reasonUnownedOrigin:
		return h.decline(reasonUnownedOrigin, "", nil, nil)
	case reasonPathRequired:
		h.logger.WarnContext(ctx, "gitcred.path.missing", "instance", o.base.instance,
			"detail", "a connection is saved under a path, so git must send the repository's path: set credential.useHttpPath")
		return h.decline(reasonPathRequired, pathLine(o.base.instance), out, diag)
	case reasonAmbiguousOwner:
		h.logger.WarnContext(ctx, "gitcred.owner.ambiguous", "instance", o.base.instance, "base_path", o.base.basePath(),
			"detail", "two connections are saved for one place, so neither was handed to git: remove one")
		return h.decline(reasonAmbiguousOwner, ambiguousLine(o.base.instance+o.base.basePath()), out, diag)
	}
	rec, err := o.source.Current(ctx)
	if err == nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	username, reason := "", unusable(err)
	if reason == "" {
		username, reason = usernameOf(&rec)
	}
	if reason != "" {
		h.logger.WarnContext(ctx, "gitcred.credential.declined",
			"family", o.source.Family().String(), "instance", o.base.instance, "reason", reason)
		return h.decline(reason, declineLine(reason, o.base.instance), h.quits(reason, out), diag)
	}
	lines := "username=" + username + "\npassword=" + rec.Token.Reveal() + "\n"
	if !rec.Expiry.IsZero() {
		lines += "password_expiry_utc=" + strconv.FormatInt(rec.Expiry.Unix(), 10) + "\n"
	}
	if _, err := io.WriteString(out, lines); err != nil {
		return errAnswerUnwritten
	}
	return nil
}

// quits is where a decline for reason tells git to ask nobody else, or nil where
// [Helper.PassOn] lets it.
func (h *Helper) quits(reason string, out io.Writer) io.Writer {
	if h.PassOn && (reason == reasonReconnectRequired || reason == reasonNoAccount) {
		return nil
	}
	return out
}

func (h *Helper) erase(ctx context.Context, attrs attributes) error {
	r, refused := remoteOf(attrs)
	if refused != "" {
		return nil
	}
	sources, err := h.sources(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		h.logger.WarnContext(ctx, "gitcred.connections.unread",
			"code", forgeapi.CodeStoreFailed, "diag_id", transport.DiagID())
		return nil
	}
	o := ownerOf(sources, &r)
	if o.reason != "" {
		return nil
	}
	family := o.source.Family()
	if h.counters.HelperErase != nil {
		h.counters.HelperErase(transport.Product(family))
	}
	h.logger.InfoContext(ctx, "gitcred.connection.kept", "family", family.String(), "instance", o.base.instance,
		"detail", "git asked to erase the credential, and a connection is removed only in the app")
	return nil
}

// owner is a get's decision: the owning source and its base, or a reason none
// is served. For path_required, base is the path-scoped connection's; for
// ambiguous_owner, the base the owners share.
type owner struct {
	source *creds.StoredSource
	reason string
	base   base
}

// ownerOf decides r's owner over every source. Without a path, a path-scoped
// connection on r's origin makes every connection there path_required: the
// root's token would reach a sibling application git sent no path for.
func ownerOf(sources []*creds.StoredSource, r *remote) owner {
	best := owner{reason: reasonUnownedOrigin}
	tied := false
	for _, src := range sources {
		b, ok := baseOf(src.Destination().Web())
		if !ok || b.origin != r.origin {
			continue
		}
		if !r.hasPath && b.scoped() {
			return owner{reason: reasonPathRequired, base: b}
		}
		if !b.covers(r) {
			continue
		}
		switch {
		case best.reason != "" || len(b.path) > len(best.base.path):
			best, tied = owner{source: src, base: b}, false
		case len(b.path) == len(best.base.path):
			tied = true
		}
	}
	if tied {
		return owner{reason: reasonAmbiguousOwner, base: best.base}
	}
	return best
}

// decline counts one decline, writes quit=1 to out where out is not nil, and then
// line to diag where diag is not nil: a person's line that cannot be written still
// leaves git told.
func (h *Helper) decline(reason, line string, out, diag io.Writer) error {
	if h.counters.HelperDecline != nil {
		h.counters.HelperDecline(transport.Own(reason))
	}
	if out != nil {
		if _, err := io.WriteString(out, "quit=1\n"); err != nil {
			return errAnswerUnwritten
		}
	}
	if diag != nil {
		if _, err := io.WriteString(diag, line+"\n"); err != nil {
			return errDiagUnwritten
		}
	}
	return nil
}

func inputLine(attr string) string {
	return "git credential helper: git's " + attr + " attribute is not one this helper accepts, so no credential was handed to git"
}

func unreadableLine(id string) string {
	return "git credential helper: the saved connections cannot be read (diag_id " + id + "), so no credential was handed to git"
}

func pathLine(host string) string {
	return "git credential helper: a connection to " + host +
		" is saved under a path, so git must send the repository's path; set credential.useHttpPath for this origin"
}

func ambiguousLine(place string) string {
	return "git credential helper: two connections are saved for " + place +
		", so neither was handed to git; remove one"
}

// declineLine is what a person reads when git exits naming no cause, so it
// says what was refused and what fixes it.
func declineLine(reason, instance string) string {
	switch reason {
	case reasonUnavailable:
		return "git credential helper: the token for " + instance +
			" could not be renewed or read just now, so it was not handed to git; retry in a moment"
	case reasonNoAccount:
		return "git credential helper: the connection to " + instance +
			" records no account name, which this forge needs as the git username; connect it again"
	}
	return "git credential helper: the stored credential for " + instance +
		" cannot be used or renewed; reconnect it"
}

// unusable is the reason err, a source's refusal of its record, declines, empty
// for none: the person connects again, or git asks again later.
func unusable(err error) string {
	fe, _ := errors.AsType[*forgeapi.Error](err)
	switch {
	case err == nil:
		return ""
	case fe != nil && fe.Code == forgeapi.CodeReconnectRequired:
		return reasonReconnectRequired
	}
	return reasonUnavailable
}

// usernameOf is the username git sends with rec's token, or the reason rec is
// declined.
func usernameOf(rec *creds.Record) (username, reason string) {
	switch rec.Family {
	case forgeapi.FamilyGitHub:
		username = usernameGitHub
	case forgeapi.FamilyGitLab:
		username = usernameGitLab
	case forgeapi.FamilyGitea:
		if rec.Account == "" {
			return "", reasonNoAccount
		}
		username = rec.Account
	default:
		return "", reasonReconnectRequired
	}
	// A newline in the account would write further attributes, a url among
	// them, which git reads as the credential's origin. A stored token is held
	// to RFC 6749's VSCHAR, which carries none.
	if strings.ContainsAny(username, "\n\x00") {
		return "", reasonReconnectRequired
	}
	return username, ""
}

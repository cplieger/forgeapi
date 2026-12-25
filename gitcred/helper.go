package gitcred

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"time"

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
	reasonExpired           = "expired"
	reasonRefreshing        = "refreshing"
	reasonReconnectRequired = "reconnect_required"
	reasonSpent             = "spent"
	reasonNoAccount         = "no_account"
	reasonStoreUnreadable   = "store_unreadable"
	reasonSourceFailed      = "source_failed"
	reasonAppJWT            = "app_jwt"
	reasonOtherDestination  = "other_destination"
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

// Helper answers git's credential-helper protocol and is safe for concurrent
// use. [New]'s reads a [creds.ReadOnlyFileStore]: a get's owner is the record
// whose web base has the remote's scheme, host and effective port and the
// longest path the remote's path starts with, decided over one
// [creds.Snapshot] whatever the key order. [NewTokenHelper]'s owns its one
// connection's web base by the same rule. Neither writes anything or renews a
// token.
type Helper struct {
	store    *creds.ReadOnlyFileStore
	token    *tokenSource
	logger   *slog.Logger
	counters transport.Counters
}

// New builds the helper over r, reading the logger and the counters from
// opts; every other option is ignored. r must not be nil.
func New(r *creds.ReadOnlyFileStore, opts ...forgeapi.Option) *Helper {
	logger, counters := link.Observers(opts)
	return &Helper{store: r, logger: logger, counters: counters}
}

// Serve answers one git invocation: action is git's operation argument, in its
// attribute block, out what git reads back, diag one line for a person. A get
// answers username, password and, where a stored record expires,
// password_expiry_utc. A decline writes no password, is counted through
// [forgeapi.Counters.HelperDecline] and writes quit=1 unless the input was
// refused or nothing the helper serves owns the remote: a store it could read
// with no record owning it, or a connection whose base does not. An erase is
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
		h.logger.WarnContext(ctx, "forgeapi git credential input refused", "attribute", refused)
		return h.decline(reasonInputInvalid, inputLine(refused), nil, diag)
	}
	if h.token != nil {
		return h.tokenGet(ctx, &r, out, diag)
	}
	snap, err := h.store.Snapshot(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		id := transport.DiagID()
		h.logger.WarnContext(ctx, "forgeapi git credential helper cannot read the store",
			"code", forgeapi.CodeStoreFailed, "diag_id", id)
		return h.decline(reasonStoreUnreadable, unreadableLine(id), out, diag)
	}
	o := ownerOf(snap, &r)
	switch o.reason {
	case reasonUnownedOrigin:
		return h.decline(reasonUnownedOrigin, "", nil, nil)
	case reasonPathRequired:
		h.logger.WarnContext(ctx, "forgeapi git credential needs the repository path", "instance", o.base.instance)
		return h.decline(reasonPathRequired, pathLine(o.base.instance), out, diag)
	case reasonAmbiguousOwner:
		h.logger.WarnContext(ctx, "forgeapi git credential owner is ambiguous",
			"instance", o.base.instance, "base_path", o.base.basePath())
		return h.decline(reasonAmbiguousOwner, ambiguousLine(o.base.instance+o.base.basePath()), out, diag)
	}
	rec := &o.entry.Record
	username, reason := answer(&o.entry, time.Now())
	if reason != "" {
		h.logger.WarnContext(ctx, "forgeapi git credential declined",
			"family", rec.Family.String(), "instance", o.base.instance, "reason", reason)
		return h.decline(reason, declineLine(reason, o.base.instance), out, diag)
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

func (h *Helper) erase(ctx context.Context, attrs attributes) error {
	r, refused := remoteOf(attrs)
	if refused != "" {
		return nil
	}
	if h.token != nil {
		return h.tokenErase(ctx, &r)
	}
	snap, err := h.store.Snapshot(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		h.logger.WarnContext(ctx, "forgeapi git credential helper cannot read the store",
			"code", forgeapi.CodeStoreFailed, "diag_id", transport.DiagID())
		return nil
	}
	o := ownerOf(snap, &r)
	if o.reason != "" {
		return nil
	}
	family := o.entry.Record.Family
	if h.counters.HelperErase != nil {
		h.counters.HelperErase(transport.Product(family))
	}
	h.logger.InfoContext(ctx, "forgeapi git credential erase kept the connection",
		"family", family.String(), "instance", o.base.instance)
	return nil
}

// owner is a get's decision over one snapshot: the owning entry and its base,
// or a reason no record is served. For path_required, base is the
// path-scoped record's; for ambiguous_owner, the base the owners share.
type owner struct {
	entry  creds.Entry
	reason string
	base   base
}

// ownerOf decides r's owner over every record of snap. Without a path, a
// path-scoped record on r's origin makes every record there path_required:
// the root's token would reach a sibling application git sent no path for.
func ownerOf(snap creds.Snapshot, r *remote) owner {
	best := owner{reason: reasonUnownedOrigin}
	tied := false
	for _, key := range snap.Keys() {
		e := snap.Load(key)
		b, ok := baseOf(e.Record.WebBaseURL)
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
			best, tied = owner{entry: e, base: b}, false
		case len(b.path) == len(best.base.path):
			tied = true
		}
	}
	if tied {
		return owner{reason: reasonAmbiguousOwner, base: best.base}
	}
	return best
}

// decline counts one decline, writes line to diag where diag is not nil and
// quit=1 to out where out is not nil.
func (h *Helper) decline(reason, line string, out, diag io.Writer) error {
	if h.counters.HelperDecline != nil {
		h.counters.HelperDecline(transport.Own(reason))
	}
	if diag != nil {
		if _, err := io.WriteString(diag, line+"\n"); err != nil {
			return errDiagUnwritten
		}
	}
	if out != nil {
		if _, err := io.WriteString(out, "quit=1\n"); err != nil {
			return errAnswerUnwritten
		}
	}
	return nil
}

func inputLine(attr string) string {
	return "git credential helper: git's " + attr + " attribute is not one this helper accepts, so no credential was handed to git"
}

func unreadableLine(id string) string {
	return "git credential helper: the credential store cannot be read (diag_id " + id + "), so no credential was handed to git"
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
	case reasonExpired:
		return "git credential helper: the token for " + instance +
			" has expired and was not handed to git; the server holding this connection renews it, so retry once it is running"
	case reasonRefreshing:
		return "git credential helper: the token for " + instance +
			" is being renewed by the server holding this connection, so it was not handed to git; retry in a moment"
	case reasonSpent:
		return "git credential helper: the stored credential for " + instance +
			" was spent by a refresh whose new token this machine lost, so it was not handed to git; reconnect it"
	case reasonNoAccount:
		return "git credential helper: the connection to " + instance +
			" records no account name, which this forge needs as the git username; connect it again"
	}
	return "git credential helper: the stored credential for " + instance +
		" cannot be used or renewed; reconnect it"
}

// answer is the username git sends with e's token, or the reason e is
// declined.
func answer(e *creds.Entry, now time.Time) (username, reason string) {
	rec := &e.Record
	if e.Unopenable {
		return "", reasonReconnectRequired
	}
	if reason := standing(rec, now); reason != "" {
		return "", reason
	}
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
	// them, which git reads as the credential's origin. The store holds a
	// token to RFC 6749's VSCHAR, which carries none.
	if strings.ContainsAny(username, "\n\x00") {
		return "", reasonReconnectRequired
	}
	return username, ""
}

// standing is the reason rec's token cannot be handed over, empty where it
// can. A usability mark is a verdict the writer's refresh reached, so it
// declines whatever the expiry says. An expired token reads as expired where
// the writer can still renew it, and as reconnect-required where nothing can.
// Only a static token may state no expiry. An App record holds no token the
// helper can hand over: the writer mints those.
func standing(rec *creds.Record, now time.Time) string {
	switch {
	case rec.Usability == creds.UsabilitySpent:
		return reasonSpent
	case rec.Usability == creds.UsabilityRefreshing:
		return reasonRefreshing
	case rec.Usability != creds.UsabilityUnmarked:
		return reasonReconnectRequired
	case rec.Kind != forgeapi.CredKindStatic && rec.Kind != forgeapi.CredKindRotatingOAuth:
		return reasonReconnectRequired
	case rec.Kind == forgeapi.CredKindRotatingOAuth && rec.Expiry.IsZero():
		return reasonReconnectRequired
	case rec.Expiry.IsZero(), now.Before(rec.Expiry):
		return ""
	case renewable(rec, now):
		return reasonExpired
	}
	return reasonReconnectRequired
}

// renewable reports whether the writer's refresh can still rotate rec: a
// family with a token endpoint, and a refresh token short of its own expiry.
func renewable(rec *creds.Record, now time.Time) bool {
	refreshes := rec.Family == forgeapi.FamilyGitHub || rec.Family == forgeapi.FamilyGitLab
	return refreshes && !rec.RefreshToken.IsZero() &&
		(rec.RefreshExpiry.IsZero() || now.Before(rec.RefreshExpiry))
}

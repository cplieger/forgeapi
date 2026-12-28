package forgeapi

import (
	"context"
	"log/slog"
	"strconv"
	"sync/atomic"

	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

func init() {
	link.ConnOf = linkConnOf
	link.ErrorOf = linkErrorOf
	link.DestinationAtRest = linkDestinationAtRest
	link.Core = linkCore
	link.AppConnection = linkAppConnection
	link.Observers = linkObservers
	link.ListSettings = linkListSettings
	link.FakeInstance = linkFakeInstance
	link.WireTap = linkWireTap
}

// fakes numbers every link.FakeInstance answer of the process.
var fakes atomic.Int64

// linkFakeInstance is the option behind link.FakeInstance.
func linkFakeInstance() any {
	mount := "/fake" + strconv.FormatInt(fakes.Add(1), 10)
	return optionFunc(func(s *transport.Settings) { s.InstanceMount = mount })
}

// linkWireTap is the option behind link.WireTap.
func linkWireTap(tap func(transport.WireRecord)) any {
	return optionFunc(func(s *transport.Settings) { s.WireTap = tap })
}

// linkListSettings is resolveList behind link.ListSettings's type. opts is a
// []ListOption; any other is a bug in this module.
func linkListSettings(opts any) (transport.ListSettings, error) {
	o, ok := opts.([]ListOption)
	if !ok {
		panic("forgeapi: link.ListSettings takes a []ListOption")
	}
	return resolveList(o...)
}

// linkObservers is the logger and the counters opts, a []Option, resolve to.
// Any other opts is a bug in this module.
func linkObservers(opts any) (*slog.Logger, transport.Counters) {
	o, ok := opts.([]Option)
	if !ok {
		panic("forgeapi: link.Observers takes a []Option")
	}
	set := resolveOptions(&Connection{}, o...)
	if set.Logger == nil {
		return slog.Default(), set.Counters
	}
	return set.Logger, set.Counters
}

// linkAppConnection is checkAppConnection behind link.AppConnection's type.
// conn is a Connection and opts a []Option; any other is a bug in this
// module.
func linkAppConnection(conn, opts any) error {
	c, okConn := conn.(Connection)
	o, okOpts := opts.([]Option)
	if !okConn || !okOpts {
		panic("forgeapi: link.AppConnection takes a Connection and a []Option")
	}
	return checkAppConnection(&c, o)
}

// linkDestinationAtRest is destinationAtRest behind link.DestinationAtRest's
// type. conn is a Connection and opts a []Option; any other is a bug in this
// module.
func linkDestinationAtRest(conn, opts any) ([32]byte, error) {
	c, okConn := conn.(Connection)
	o, okOpts := opts.([]Option)
	if !okConn || !okOpts {
		panic("forgeapi: link.DestinationAtRest takes a Connection and a []Option")
	}
	return destinationAtRest(&c, o)
}

// linkConnOf is c's connection as the seam sends on it. c is a *Client, the
// only value seam.Of passes; any other is a bug in this module.
func linkConnOf(c any) link.Conn {
	client, ok := c.(*Client)
	if !ok {
		panic("forgeapi: link.ConnOf takes a *Client")
	}
	return seamConn{c: client}
}

// seamConn is a client's [link.Conn].
type seamConn struct{ c *Client }

func (s seamConn) Wire() *transport.Conn { return s.c.d.wire() }

func (s seamConn) ErrOf(err error) error { return s.c.errOf(err) }

func (s seamConn) ListPages() int { return s.c.d.wire().Budget().ListPages }

func (s seamConn) StatesNext(ctx context.Context, req *transport.Request, resp *transport.Response, page int) (bool, error) {
	gl, ok := s.c.d.(*gitlabClient)
	if !ok {
		return false, localError(CodeRequestInvalid, "only a GitLab answer to a list paged by number states its next page, and this client is of another family")
	}
	return gl.statesNext(ctx, req.Op, resp, page)
}

// Product is the spec column of the client's product, Forgejo's apart from
// Gitea's although one family client sends both by Gitea's rows: an
// extension serves the two as two forges.
func (s seamConn) Product() spec.Product {
	if s.c.Caps().Product == ProductForgejo {
		return spec.Forgejo
	}
	return specProduct(s.c.d.wire().Product())
}

func (s seamConn) Held() (version string, read bool, held *transport.Failure) {
	version, state, held := s.c.d.holder().settled()
	return version, state == VersionRead, held
}

func (s seamConn) Version(ctx context.Context) (context.Context, string, error) {
	return s.c.d.holder().need(ctx)
}

func (s seamConn) Send(ctx context.Context, variant, row string, req *transport.Request) (*transport.Response, error) {
	return s.c.d.send(call(ctx, s.c.d.wire(), req.Op, variant), row, req)
}

// SendAsApp sends req on the App source's own transport: the client's
// transport holds one credential, the installation token.
func (s seamConn) SendAsApp(ctx context.Context, variant, row string, req *transport.Request) (*transport.Response, int64, error) {
	gh, ok := s.c.d.(*githubClient)
	if !ok {
		return nil, 0, localError(CodeRequestInvalid, "this family serves no App JWT exchange")
	}
	app, installation := appWireOf(gh.credential)
	if app == nil {
		return nil, 0, localError(CodeRequestInvalid, "this client's credential source holds no App key")
	}
	req = declare(app, row, req)
	// Each attempt signs a new JWT and the read cache keys by Authorization,
	// so a held answer would never be asked for again.
	req.Unconditional = true
	resp, err := app.Do(call(ctx, app, req.Op, variant), req)
	return resp, installation, err
}

func (s seamConn) ReadStored(ctx context.Context, op, address string, limit int64) ([]byte, error) {
	return s.c.d.wire().ReadStored(ctx, op, address, limit)
}

// extensionListing refuses what an extension list takes no option for: every
// filter but, on a list of runs, the run state.
func extensionListing(set *transport.ListSettings, list string, runs bool) error {
	if !runs {
		if err := takesNoRunFilter(set, list); err != nil {
			return err
		}
	}
	if err := takesNoRunPlace(set, list); err != nil {
		return err
	}
	switch {
	case set.SinceSet:
		return localError(CodeListSinceInvalid, list+" takes no WithSince")
	case set.OwnerSet:
		return localError(CodeRequestInvalid, list+" lists under its own scope and takes no WithOwner")
	case set.VisibilitySet:
		return localError(CodeRequestInvalid, list+" takes no WithVisibility")
	}
	return takesNoItemFilter(set, list)
}

// List is one page of a REST list on a GitHub or GitLab client; extension
// lists are served on those families alone, so on any other it is refused
// with nothing sent.
func (s seamConn) List(ctx context.Context, variant, row, scope string, runs bool, opts any, req *transport.Request, decode func(*transport.Response) (link.PageRows, error)) (next string, partial any, err error) {
	o, ok := opts.([]ListOption)
	if !ok {
		panic("forgeapi: link.Conn.List takes a []ListOption")
	}
	var set transport.ListSettings
	switch s.c.d.(type) {
	case *githubClient:
		set, err = githubListOptions(o)
	case *gitlabClient:
		set, err = gitlabListing(o)
	default:
		return "", nil, localError(CodeRequestInvalid, "this family serves no extension list")
	}
	if err == nil {
		err = extensionListing(&set, req.Op, runs)
	}
	if err != nil {
		return "", nil, err
	}
	ctx = call(ctx, s.c.d.wire(), req.Op, variant)
	var cursor Cursor
	var held *Partial
	switch d := s.c.d.(type) {
	case *githubClient:
		cursor, held, err = d.restList(ctx, row, scope, &set, req, decode)
	case *gitlabClient:
		cursor, held, err = d.restList(ctx, row, scope, &set, req, decode)
	}
	if held != nil {
		partial = held
	}
	return string(cursor), partial, err
}

// FreshVersion reads a GitLab instance's version now, as the own
// preflight of variant's operation.
func (s seamConn) FreshVersion(ctx context.Context, variant string) (string, error) {
	gl, ok := s.c.d.(*gitlabClient)
	e, _, served := spec.Start(spec.GitLab, variant)
	if !ok || !served {
		return "", localError(CodeRequestInvalid, "this family's writes read no version fresh")
	}
	op := e.Op()
	ed, err := gl.edition(call(ctx, gl.core, op, variant), op)
	return ed.version, err
}

func (s seamConn) Run(w *githubwire.WorkflowRun) any {
	return s.github().normalizeRun(w, githubRepoRef(w.Repository.FullName))
}

func (s seamConn) Repo(w *githubwire.RestRepo) (any, bool) {
	if w.FullName == "" {
		return Repository{}, false
	}
	repo := githubNormalizeRepo(s.github().core, w)
	ok := repoRowOK(&repo)
	return repo, ok
}

func (seamConn) Owner(w *githubwire.RestAccount) any {
	return Owner{ForgeID: w.ID, Login: w.Login, Kind: ownerKindOf(w.Type), WebURL: w.WebURL}
}

func (s seamConn) ActorKind(typename string) any {
	return githubMapped(s.github(), "actor type", typename, githubAccountKinds)
}

func (s seamConn) Unmapped(field transport.Quoted, value string) {
	conn := s.c.d.wire()
	if counters := conn.Counters(); counters.UnknownEnumValue != nil {
		counters.UnknownEnumValue(conn.Product(), field)
	}
	conn.Logger().Warn("forgeapi unmapped enumeration value",
		"family", Family(conn.Product()).String(), "field", field.String(), "value", conn.Enumerated(nil, value))
}

func (s seamConn) Partial(reason, fetched int) any {
	return s.github().partial(PartialReason(reason), fetched)
}

// github is the client's GitHub driver; the seam reaches these conversions
// only from a GitHub extension's served row.
func (s seamConn) github() *githubClient {
	gh, ok := s.c.d.(*githubClient)
	if !ok {
		panic("forgeapi: a GitHub conversion on a client of another family")
	}
	return gh
}

var _ link.Conn = seamConn{}

// Package seam is how an extension package of this module reaches the base.
// Every exchange it sends is a row of the one spec table, built from that
// row's route and declared keys alone, sent through the client's own
// transport, and answered as nil, a *forgeapi.Error or a context error.
package seam

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/relay"
	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/forgeapi/v3/internal/transport"
	"github.com/cplieger/go/masked"
)

// Conn is an extension's handle on one client's connection. Only [Of]
// makes one.
type Conn struct {
	client *forgeapi.Client
	base   link.Conn
}

// Of is c's connection.
func Of(c *forgeapi.Client) *Conn { return &Conn{client: c, base: link.ConnOf(c)} }

// Answer is err as the client answers its own methods' errors, carrying its
// posture.
func (x *Conn) Answer(err error) error { return x.base.ErrOf(err) }

// ListPages is the client's page bound of one list ([forgeapi.WithListPages]),
// for a list that counts its pages itself.
func (x *Conn) ListPages() int { return x.base.ListPages() }

// Refusal is e, a refusal an operation answers inside its result, as
// [Conn.Answer] answers an error; nil stays nil.
func (x *Conn) Refusal(e *forgeapi.Error) *forgeapi.Error {
	if e == nil {
		return nil
	}
	out, _ := x.base.ErrOf(e).(*forgeapi.Error)
	return out
}

// Op is one extension operation of the spec table. [Lookup] is its only
// constructor.
type Op struct{ pkg, method, name string }

// Lookup is the operation the spec table holds for extension package pkg,
// its module-relative path, under the method name name, called only from
// that package's generated zz_ops.go: two families' packages of one name
// spell their operations alike. It panics on a pair no entry holds, so a
// missing row fails every test of the package at init.
func Lookup(pkg, name string) Op {
	for i := range spec.Table {
		if e := &spec.Table[i]; e.Method == name && e.Package == pkg && pkg != "" {
			return Op{pkg: pkg, method: e.Method, name: e.Op()}
		}
	}
	panic("seam: the spec table holds no operation " + name + " of " + pkg)
}

// Call is what an extension says about one exchange. The row holds the
// method, the route, the pool, the price and the credential, redirect and
// replay policies.
type Call struct {
	// Body is the request's JSON body, nil for none.
	Body any
	// Query holds only keys the row declares; any other is refused
	// [forgeapi.CodeRequestInvalid] with nothing sent.
	Query url.Values
	// Row names the entry's row the exchange sends, empty for the row its
	// variant starts on; a name the entry lacks is refused
	// [forgeapi.CodeRequestInvalid] with nothing sent.
	Row string
	// Variant is the alternative of the entry's variant the call takes,
	// "org" for "actions.ReadRunner:org", empty for the entry's first; one
	// the entry lacks is refused [forgeapi.CodeRequestInvalid] with nothing
	// sent.
	Variant string
	// Segments fill the row's route placeholders in order, each checked and
	// escaped as one path segment; a count other than the route's is
	// refused [forgeapi.CodeRequestInvalid] with nothing sent.
	Segments []string
	// Names are the indexes of Segments holding a free-form name, such as
	// a GitHub environment's, each sent percent-escaped as one argument
	// rather than held to a segment's bytes.
	Names []int
	// Refs are the indexes of Segments holding a branch or tag name, each
	// sent as one argument with its "/" encoded and refused
	// [forgeapi.CodeRefInvalid] where it is no ref ([IsRef]).
	Refs []int
	// Answers are the statuses of 300 or more the extension reads as an
	// answer rather than as the base's refusal.
	Answers []int
	// Problem is what an answer at a status of 400 or more Answers lists
	// decodes into, where its body is not the answer type's shape: a
	// list's error object. Nil decodes it as every answer.
	Problem any
	// Secrets are the values the call carries beyond the credential, in its
	// path or its body: every text quoted from its answer redacts each.
	Secrets []masked.Secret
	// Runs says a [List] call lists workflow runs, so it takes
	// [forgeapi.WithRunState], folded into its continuation; the call's
	// Query carries the state as the row spells it.
	Runs bool
	// Unsettled says a write's answer of 500 or more, a limit aside, may
	// follow its effect, since a handler can fail after it: it answers
	// [forgeapi.CodeOutcomeUnknown], transient and not retryable, rather
	// than the base's refusal.
	Unsettled bool
	// Project says Segments[0] holds a GitLab project's namespace path,
	// sent as one argument with its separators encoded ([GitLabProject]).
	Project bool
}

// Answer is one exchange's answer: its status, and the refusal
// [Answer.Refuse] builds from it.
type Answer struct {
	refuse func(code string, said transport.Quoted) *transport.Failure
	quote  func(text string) transport.Quoted
	base   func() error
	next   func(page int) (bool, error)
	// Moved is a list document's move: its answer named the repository
	// under another name. Nil otherwise.
	Moved *forgeapi.Move
	// RepoForgeID is a repository-scoped document's repository id, as the
	// seam checked it. Zero otherwise.
	RepoForgeID int64
	Status      int
}

// Words is an error's text, library words ([Say]).
type Words struct{ q transport.Quoted }

// Say is library words. text must be a constant expression, which the
// module's sink guard holds.
func Say(text string) Words { return Words{q: transport.Own(text)} }

// Refuse is the extension's own refusal of a status it read as an answer:
// code, which must be a root Code* constant [codes.Answered] gives a kind,
// at that kind, with the answer's status and figures, words as its message
// and, on a role or scope refusal, the row's Needs column as
// [forgeapi.Error.Needs].
func (a Answer) Refuse(code string, words Words) *forgeapi.Error {
	e, _ := link.ErrorOf(a.refuse(code, words.q)).(*forgeapi.Error)
	return e
}

// Refused is the base's own refusal of this answer, as it maps the status
// on a call that lists none among its Answers.
func (a Answer) Refused() error { return errorOf(a.base()) }

// StatesNext reports whether this answer, a GitLab REST answer at page of a
// page-numbered list, states a page after it, refused
// [forgeapi.CodeAnswerMismatch] where it states no verdict a walk can follow,
// as the base's own lists read it, and [forgeapi.CodeRequestInvalid] on the
// zero Answer.
func (a Answer) StatesNext(page int) (bool, error) {
	if a.next == nil {
		return false, Invalid(Say(zeroAnswer))
	}
	more, err := a.next(page)
	return more, errorOf(err)
}

// zeroAnswer is the refusal of a page read on the zero [Answer], which no
// exchange returned.
const zeroAnswer = "the answer read is the zero Answer, which no exchange returned"

// PageInfo is a GraphQL connection's page position as both families answer
// it, named here because an extension may import no internal package but
// this one.
type PageInfo = relay.PageInfo

// Next is the cursor the page after p is asked after, p a connection's
// position in this answer's document, sent the cursors the walk has asked
// after: empty where the connection ends at p, refused
// [forgeapi.CodeAnswerMismatch] where p states no verdict
// ([relay.PageInfo.Next]), as the base's own lists read it, and
// [forgeapi.CodeRequestInvalid] on the zero Answer.
func (a Answer) Next(p PageInfo, sent ...string) (string, error) {
	if a.refuse == nil {
		return "", Invalid(Say(zeroAnswer))
	}
	next, ok := p.Next(sent...)
	if !ok {
		return "", a.Refuse(forgeapi.CodeAnswerMismatch, Say(relay.Unstated))
	}
	return next, nil
}

// RefuseQuoting is [Answer.Refuse] with the forge's own text said after
// words, quoted as every answer's text is: one line, bounded, and every
// secret the exchange carries redacted.
func (a Answer) RefuseQuoting(code string, words Words, said string) *forgeapi.Error {
	e, _ := link.ErrorOf(a.refuse(code, transport.Own(words.q.String()+": "+a.quote(said).String()))).(*forgeapi.Error)
	return e
}

// Invalid is the local refusal of an input an extension cannot send, before
// any request: [forgeapi.CodeRequestInvalid] with words as its message and,
// as every local refusal, no operation.
func Invalid(words Words) error {
	fe := transport.Local(codes.RequestInvalid, "")
	fe.Message = words.q
	return link.ErrorOf(fe)
}

// Support is op's verdict on this client and the evidence behind it, from
// what the client holds; it sends nothing. A row under a version floor
// answers [forgeapi.SupportUnknown] until a read of the instance's version
// answered, with the held refusal's evidence, its Needs among it.
func (x *Conn) Support(op Op) (forgeapi.Support, forgeapi.Evidence) {
	s, ev, _ := x.verdict(op, "")
	return s, ev
}

// SupportRow is [Conn.Support]'s verdict on row of op's entry rather than
// its start row: a part of the operation only some products serve. It
// sends nothing.
func (x *Conn) SupportRow(op Op, row string) (forgeapi.Support, forgeapi.Evidence) {
	s, ev, _ := x.verdict(op, row)
	return s, ev
}

// SupportAll is the first of ops' [Conn.Support] verdicts that is not
// [forgeapi.SupportYes], with its evidence, or the last op's; it sends
// nothing.
func (x *Conn) SupportAll(ops ...Op) (forgeapi.Support, forgeapi.Evidence) {
	var s forgeapi.Support
	var ev forgeapi.Evidence
	for _, op := range ops {
		if s, ev = x.Support(op); s != forgeapi.SupportYes {
			break
		}
	}
	return s, ev
}

// ID is a positive id as a route segment, or the refusal
// [forgeapi.CodeRequestInvalid] of one that is not positive, which names no
// record GitHub holds, before any request.
func ID(n int64) (string, error) {
	if n < 1 {
		return "", Invalid(Say("the id is not positive"))
	}
	return strconv.FormatInt(n, 10), nil
}

// Require is [Conn.Support]'s verdict as a refusal, nil where op is served:
// [forgeapi.KindUnsupported] with [forgeapi.CodeCapabilityUnsupported], or
// the held version refusal or failure itself. It sends nothing.
func (x *Conn) Require(ctx context.Context, op Op) error {
	s, ev, held := x.verdict(op, "")
	switch {
	case s == forgeapi.SupportYes:
		return nil
	case held != nil:
		return link.ErrorOf(held)
	}
	return x.refuse(ctx, op, s, ev)
}

// verdict is op's support on its row named, its start row where name is
// empty, its evidence and, while the version state decides it, the refusal
// or failure held beside it.
func (x *Conn) verdict(op Op, name string) (forgeapi.Support, forgeapi.Evidence, *transport.Failure) {
	e, row, ok := x.served(op)
	if ok && name != "" {
		row, ok = e.Row(name)
	}
	if !ok {
		return forgeapi.SupportNo, forgeapi.Evidence{Source: forgeapi.EvidenceDefault, Detail: "this library carries no such operation for this product"}, nil
	}
	if row.HostedOnly && !x.Hosted() {
		return forgeapi.SupportNo, hostedOnly, nil
	}
	floor := x.floor(&row)
	if floor == "" {
		return forgeapi.SupportYes, forgeapi.Evidence{Source: forgeapi.EvidenceDefault, Detail: "served on every version of this product"}, nil
	}
	version, read, held := x.base.Held()
	switch {
	case read && spec.VersionAtLeast(version, floor):
		return forgeapi.SupportYes, forgeapi.Evidence{Source: forgeapi.EvidenceVersion, Detail: "served from " + floor}, nil
	case read:
		return forgeapi.SupportNo, below(floor), nil
	case held != nil:
		e, _ := link.ErrorOf(held).(*forgeapi.Error)
		return forgeapi.SupportUnknown, e.Evidence, held
	}
	return forgeapi.SupportUnknown, forgeapi.Evidence{Source: forgeapi.EvidenceMetadata, Detail: "the instance's version is not read yet"}, nil
}

// hostedOnly is the evidence of a row only github.com serves.
var hostedOnly = forgeapi.Evidence{Source: forgeapi.EvidenceDefault, Detail: "served on github.com alone: no self-managed release lists the route"}

// Hosted reports whether this client's instance is github.com, which serves
// routes and request members no GHES release lists.
func (x *Conn) Hosted() bool { return x.client.Caps().Instance == forgeapi.GitHubDotCom }

func below(floor string) forgeapi.Evidence {
	return forgeapi.Evidence{Source: forgeapi.EvidenceVersion, Detail: "served from " + floor, Floor: floor}
}

// refuse is the capability refusal of op at s, with nothing sent.
func (x *Conn) refuse(ctx context.Context, op Op, s forgeapi.Support, ev forgeapi.Evidence) error {
	support := transport.SupportUnknown
	if s == forgeapi.SupportNo {
		support = transport.SupportNo
	}
	return link.ErrorOf(x.base.Wire().Refuse(ctx, op.name, op.name, support, transport.Evidence{
		Source: string(ev.Source), Detail: transport.Own(ev.Detail), Floor: ev.Floor,
	}))
}

// floor is row's version floor on this client, "" where none applies.
func (x *Conn) floor(row *spec.Row) string {
	if instance := x.client.Caps().Instance; instance == forgeapi.GitHubDotCom || instance == forgeapi.GitLabDotCom {
		return ""
	}
	return row.Floor
}

// Read sends call's row of op on this client as a read and decodes its
// answer into into: a 2xx answer, or one at a status call lists. Any other
// status is the base's refusal. A row under a version floor reads the
// instance's version first where the held state is due, and is refused below
// the floor with nothing of its own sent. It answers nil, a *forgeapi.Error
// or a context error.
func (x *Conn) Read(ctx context.Context, op Op, call *Call, into any) (Answer, error) {
	return x.exchange(ctx, op, call, into, reads)
}

// ReadAsApp is [Conn.Read]'s checks and answer for a request sent by
// [link.Conn.SendAsApp] under the App's JWT, with the installation id of the
// App source the client's token came from. A client whose source is no creds
// App source is refused [forgeapi.CodeRequestInvalid] with nothing sent.
func (x *Conn) ReadAsApp(ctx context.Context, op Op, call *Call, into any) (Answer, int64, error) {
	ctx, variant, row, req, err := x.prepare(ctx, op, call, into, reads)
	if err != nil {
		return Answer{}, 0, err
	}
	resp, installation, err := x.base.SendAsApp(ctx, variant, row.Name, req)
	if err != nil {
		return Answer{}, 0, errorOf(err)
	}
	return x.answer(ctx, &row, req, resp), installation, nil
}

// ReadStored is the file at address, which an answer of op named, read whole
// up to limit bytes from the host the forge keeps files on, with none of the
// client's credentials. An address on any other host is refused
// [forgeapi.CodeAnswerMismatch] with nothing sent.
func (x *Conn) ReadStored(ctx context.Context, op Op, address string, limit int64) ([]byte, error) {
	e, _, ok := x.served(op)
	if !ok {
		return nil, x.Require(ctx, op)
	}
	body, err := x.base.ReadStored(ctx, e.Op(), address, limit)
	if err != nil {
		return nil, errorOf(err)
	}
	return body, nil
}

// Write is [Conn.Read] for a row declared a write: sent once with the
// write mark and never retried, its outcome unknown
// ([forgeapi.CodeOutcomeUnknown]) where the forge may have acted with no
// answer read. A row that is not a REST write is refused
// [forgeapi.CodeRequestInvalid] with nothing sent.
func (x *Conn) Write(ctx context.Context, op Op, call *Call, into any) (Answer, error) {
	return x.exchange(ctx, op, call, into, writes)
}

// An exchange's kind, which its row must declare.
type kind int

const (
	reads kind = iota
	writes
)

// admits reports whether row is a REST exchange of kind k.
func (k kind) admits(row *spec.Row) bool {
	switch {
	case row.Document:
		return false
	case k == writes:
		return row.Exchange == spec.ExchangeWrite
	}
	return row.Exchange == spec.ExchangeRead || row.Exchange == spec.ExchangePreflight
}

func (x *Conn) exchange(ctx context.Context, op Op, call *Call, into any, k kind) (Answer, error) {
	ctx, variant, row, req, err := x.prepare(ctx, op, call, into, k)
	if err != nil {
		return Answer{}, err
	}
	resp, err := x.base.Send(ctx, variant, row.Name, req)
	if fe, ok := errors.AsType[*transport.Failure](err); ok && k == writes && call.Unsettled && fe.Status >= http.StatusInternalServerError && fe.Kind != codes.KindRateLimited {
		fe.Code, fe.Kind, fe.Retryable = codes.OutcomeUnknown, codes.KindTransient, false
	}
	if err != nil {
		return Answer{}, errorOf(err)
	}
	return x.answer(ctx, &row, req, resp), nil
}

// prepare is the request call makes of op's row on this client, with the
// context its exchange is sent on and the variant it is sent as, or the
// refusal of a call the row does not admit, of a row that is not of kind k,
// or of a version under the row's floor, each with nothing of the row's own
// sent.
func (x *Conn) prepare(ctx context.Context, op Op, call *Call, into any, k kind) (context.Context, string, spec.Row, *transport.Request, error) {
	e, _, ok := x.served(op)
	if !ok {
		return ctx, "", spec.Row{}, nil, x.Require(ctx, op)
	}
	variant, row, ok := chosen(e, call)
	if !ok {
		return ctx, "", spec.Row{}, nil, link.ErrorOf(local(e.Op(), "this operation declares no such variant or row"))
	}
	if !k.admits(&row) {
		return ctx, "", spec.Row{}, nil, link.ErrorOf(local(e.Op(), "this operation's row is not a REST exchange of this kind"))
	}
	req, fe := request(e.Op(), &row, call, into)
	if fe != nil {
		return ctx, "", spec.Row{}, nil, link.ErrorOf(fe)
	}
	ctx, err := x.gate(ctx, op, &row)
	if err != nil {
		return ctx, "", spec.Row{}, nil, err
	}
	return ctx, variant, row, req, nil
}

// gate is the refusal of row on this client, a row only github.com serves
// or one under its version floor, after the instance's version read where
// the floor makes it due, with nothing of the row's own sent.
func (x *Conn) gate(ctx context.Context, op Op, row *spec.Row) (context.Context, error) {
	if row.HostedOnly && !x.Hosted() {
		return ctx, x.refuse(ctx, op, forgeapi.SupportNo, hostedOnly)
	}
	if floor := x.floor(row); floor != "" {
		var version string
		var err error
		if ctx, version, err = x.base.Version(ctx); err != nil {
			return ctx, errorOf(err)
		}
		if !spec.VersionAtLeast(version, floor) {
			return ctx, x.refuse(ctx, op, forgeapi.SupportNo, below(floor))
		}
	}
	return ctx, nil
}

// RequireMember is the refusal of a request member, a query key or body
// member, that self-managed instances serve only from floor, a version in
// library words, or never where floor is empty, with nothing of op's own sent: op's own refusal on a
// product that serves none of it, nil on the hosted
// instance, which runs its forge's newest release, and on a version at or
// past floor, read first where the held state makes it due. It answers
// [forgeapi.KindUnsupported] with [forgeapi.CodeCapabilityUnsupported] and
// the floor as its evidence.
func (x *Conn) RequireMember(ctx context.Context, op Op, floor Words) error {
	if _, _, ok := x.served(op); !ok {
		return x.Require(ctx, op)
	}
	switch instance := x.client.Caps().Instance; {
	case instance == forgeapi.GitHubDotCom || instance == forgeapi.GitLabDotCom:
		return nil
	case floor.q.String() == "":
		return x.refuse(ctx, op, forgeapi.SupportNo, hostedOnly)
	}
	_, version, err := x.base.Version(ctx)
	if err != nil {
		return errorOf(err)
	}
	if at := floor.q.String(); !spec.VersionAtLeast(version, at) {
		return x.refuse(ctx, op, forgeapi.SupportNo, below(at))
	}
	return nil
}

// chosen is the variant call takes of e and the row it sends: call's Row, or
// the variant's start row where it names none.
func chosen(e *spec.Entry, call *Call) (string, spec.Row, bool) {
	v := e.Variants[0]
	if call.Variant != "" {
		i := slices.IndexFunc(e.Variants, func(v spec.Variant) bool { return v.Name == e.Method+":"+call.Variant })
		if i < 0 {
			return "", spec.Row{}, false
		}
		v = e.Variants[i]
	}
	row, ok := e.Row(cmp.Or(call.Row, v.Row))
	return v.Name, row, ok
}

// answer is resp as req's [Answer], its refusal carrying row's Needs.
func (x *Conn) answer(ctx context.Context, row *spec.Row, req *transport.Request, resp *transport.Response) Answer {
	wire := x.base.Wire()
	next := func(page int) (bool, error) { return x.base.StatesNext(ctx, req, resp, page) }
	return Answer{Status: resp.Status, quote: resp.Quote, next: next, base: func() error { return wire.Refused(ctx, req, resp) }, refuse: func(code string, said transport.Quoted) *transport.Failure {
		fe := wire.FailQuoted(ctx, req.Op, transport.ExchangeOf(req), resp, code, codes.Answered[code], said)
		if code == codes.OutcomeUnknown {
			fe.Retryable = false
		}
		for _, need := range row.Needs {
			if code == codes.RoleRequired || code == codes.ScopeInsufficient {
				fe.Needs = append(fe.Needs, transport.Own(need))
			}
		}
		return fe
	}}
}

// Rows is one list page as an extension decoded it.
type Rows[T any] struct {
	// Total is the forge's stated count of the whole list, nil where it
	// states none.
	Total *int
	// Window is the count GitHub states for a route that serves at most a
	// window of it, where the rows cannot be held to Total.
	Window *int
	// Items are the rows the page answers.
	Items []T
	// Answered is how many rows the forge's page held before any was
	// dropped, which says whether the page was full.
	Answered int
}

// List reads one page of op's paged REST read on this client under opts as a
// base page, which [forgeapi.ListAll] walks. Before any page request, [forgeapi.WithOwner] and
// [forgeapi.WithVisibility] are refused [forgeapi.CodeRequestInvalid],
// [forgeapi.WithRunState] too off a run list, and [forgeapi.WithSince]
// [forgeapi.CodeListSinceInvalid]; a page stating a count below zero is refused
// [forgeapi.CodeValidation]. The row's query declares per_page and the key its
// list pages by: page for a page number, after for the forge's cursor.
func List[W, T any](ctx context.Context, x *Conn, op Op, call *Call, opts []forgeapi.ListOption, rows func(Answer, *W) (Rows[T], error)) (forgeapi.Page[T], error) {
	var held W
	ctx, variant, row, req, err := x.prepare(ctx, op, call, &held, reads)
	if err != nil {
		return forgeapi.Page[T]{}, err
	}
	var got Rows[T]
	next, partial, err := x.base.List(ctx, variant, row.Name, variant+" "+strings.Join(call.Segments, "/")+"?"+call.Query.Encode(), call.Runs, opts, req,
		func(resp *transport.Response) (link.PageRows, error) {
			answer := x.answer(ctx, &row, req, resp)
			var decoded error
			got, decoded = rows(answer, &held)
			if decoded == nil && (got.Total != nil && *got.Total < 0 || got.Window != nil && *got.Window < 0) {
				decoded = answer.Refuse(codes.Validation, Say("the list answered a total that is not a count"))
			}
			return link.PageRows{Answered: got.Answered, Window: got.Window}, decoded
		})
	if err != nil {
		return forgeapi.Page[T]{}, errorOf(err)
	}
	page := forgeapi.Page[T]{Items: got.Items, Next: forgeapi.Cursor(next), Total: got.Total}
	page.Partial, _ = partial.(*forgeapi.Partial)
	return page, nil
}

// Listing is a list call's options as every list resolves them.
type Listing struct {
	// After is the continuation the call resumes at, empty for the first
	// page.
	After forgeapi.Cursor
	// PageBound is the rows a page asks for.
	PageBound int
	// State is the run state [forgeapi.WithRunState] names, where StateSet.
	State    forgeapi.RunState
	StateSet bool
	// Since is the bound [forgeapi.WithSince] names, the zero time where none.
	Since time.Time
}

// Resolve is opts resolved as every list resolves them, or the refusal a
// list answers them with, with nothing sent; it takes no
// [forgeapi.WithSince] or [forgeapi.WithTagPrefix].
func Resolve(opts []forgeapi.ListOption) (Listing, error) {
	l, err := ResolveSince(opts)
	if err == nil && !l.Since.IsZero() {
		return Listing{}, link.ErrorOf(transport.Local(codes.ListSinceInvalid, "this extension list takes no WithSince"))
	}
	return l, err
}

// ResolveSince is [Resolve] for a list that takes [forgeapi.WithSince].
func ResolveSince(opts []forgeapi.ListOption) (Listing, error) {
	set, err := link.ListSettings(opts)
	if err != nil {
		return Listing{}, errorOf(err)
	}
	if set.TagPrefixSet {
		return Listing{}, link.ErrorOf(transport.Local(codes.RequestInvalid, "an extension list takes no WithTagPrefix"))
	}
	if set.BranchSet || set.WorkflowSet || set.WaitReasonsSet {
		return Listing{}, link.ErrorOf(transport.Local(codes.RequestInvalid, "an extension list takes no WithBranch, WithWorkflow or WithWaitReasons"))
	}
	return Listing{
		After: forgeapi.Cursor(set.After), PageBound: set.PageBound,
		State: forgeapi.RunState(set.RunState), StateSet: set.RunStateSet, Since: set.Since,
	}, nil
}

// The GitHub wire shapes the base decodes for an extension, named here
// because an extension may import no internal package but this one
// (https://docs.github.com/en/rest/actions/workflow-runs).
type (
	// GitHubRun is one workflow run.
	GitHubRun = githubwire.WorkflowRun
	// GitHubRuns is one page of a workflow run list.
	GitHubRuns = githubwire.WorkflowRuns
	// GitHubRepoRecord is one repository record.
	GitHubRepoRecord = githubwire.RestRepo
	// GitHubAccount is a user, an organization or an enterprise: an App's
	// owner or an installation's account.
	GitHubAccount = githubwire.RestAccount
)

// DecodeGitHubRun is w as the base decodes a GitHub workflow run, an unknown
// status, conclusion or event counted as the base counts its own.
func (x *Conn) DecodeGitHubRun(w *GitHubRun) forgeapi.Run {
	run, _ := x.base.Run(w).(forgeapi.Run)
	return run
}

// DecodeGitHubRepo is w as the base decodes a GitHub repository record, false
// where the record names no repository the base answers: an empty full
// name, no positive id or no addressable owner.
func (x *Conn) DecodeGitHubRepo(w *GitHubRepoRecord) (forgeapi.Repository, bool) {
	held, ok := x.base.Repo(w)
	repo, _ := held.(forgeapi.Repository)
	return repo, ok
}

// DecodeGitHubOwner is w as the base decodes a GitHub account. An
// enterprise, which carries a slug and no login, answers no login and
// [forgeapi.OwnerUnknown].
func (x *Conn) DecodeGitHubOwner(w *GitHubAccount) forgeapi.Owner {
	owner, _ := x.base.Owner(w).(forgeapi.Owner)
	return owner
}

// AppKeyValid reports whether pem is a private key the App GitHub names
// issuer can sign with, by the rules [creds.ParseAppKeyPEM] holds.
func AppKeyValid(issuer string, pem masked.Secret) bool {
	_, err := creds.ParseAppKeyPEM(issuer, []byte(pem.Reveal()))
	return err == nil
}

// FakeInstance is an option a test fake passes to all its clients and
// credential sources to be an instance of its own. It appends a path no
// other answer in the process names to their instance identity and leaves
// their web base URL unchanged, so they share no account and no hold with
// another fake's clients.
func FakeInstance() forgeapi.Option {
	own, ok := link.FakeInstance().(forgeapi.Option)
	if !ok {
		panic("seam: link.FakeInstance answers a forgeapi.Option")
	}
	return own
}

// Unmapped counts and logs value, read in field, as a member outside the
// mapping table of an enumeration the extension decodes, as the base counts
// its own.
func (x *Conn) Unmapped(field Words, value string) { x.base.Unmapped(field.q, value) }

// DecodeGitHubActorKind is an Actor's __typename as the base decodes an
// author's kind, an unknown type counted as the base counts its own.
func (x *Conn) DecodeGitHubActorKind(typename string) forgeapi.AccountKind {
	kind, _ := x.base.ActorKind(typename).(forgeapi.AccountKind)
	return kind
}

// IsRef reports whether v is a branch or tag name a route may carry as one
// argument: what a [Call]'s Refs segment admits.
func IsRef(v string) bool { return transport.CheckPathValue(v, codes.RefInvalid) == nil }

// FoldASCII is s with its ASCII letters lowercased and every other byte
// kept, the one case fold an extension applies to a value from outside.
func FoldASCII(s string) string { return transport.FoldASCII(s) }

// GlobalID is the model and the positive id of a GitLab global id, false
// for any other string: the one reading of one an extension makes.
func GlobalID(gid string) (model string, id int64, ok bool) { return gitlabwire.GlobalID(gid) }

// Partial is a list's partial marker for reason, counted as the base counts
// its own: fetched rows read and at least omitted left.
func (x *Conn) Partial(reason forgeapi.PartialReason, fetched, omitted int) *forgeapi.Partial {
	p, _ := x.base.Partial(int(reason), fetched).(*forgeapi.Partial)
	p.OmittedAtLeast = omitted
	return p
}

// RepoSegments is repo's owner and name as two route segments, or the
// refusal [forgeapi.CodeRepoRefInvalid] of a reference that is not a GitHub
// repository's, with nothing sent.
func RepoSegments(repo forgeapi.RepoRef) ([]string, error) {
	return ownerAndName(forgeapi.FamilyGitHub, repo)
}

// GiteaRepoSegments is [RepoSegments] for a Gitea or Forgejo repository.
func GiteaRepoSegments(repo forgeapi.RepoRef) ([]string, error) {
	return ownerAndName(forgeapi.FamilyGitea, repo)
}

func ownerAndName(f forgeapi.Family, repo forgeapi.RepoRef) ([]string, error) {
	if err := familyRepo(f, repo); err != nil {
		return nil, err
	}
	owner, name, _ := strings.Cut(repo.Selector, "/")
	return []string{owner, name}, nil
}

// GitLabProject is the call naming GitLab project repo, its namespace path
// as its first segment, then rest, or the refusal
// [forgeapi.CodeRepoRefInvalid] of a reference of another family or one
// that is not a GitLab project path, before any request.
func GitLabProject(repo forgeapi.RepoRef, rest ...string) (*Call, error) {
	if err := familyRepo(forgeapi.FamilyGitLab, repo); err != nil {
		return nil, err
	}
	return &Call{Segments: append([]string{repo.Selector}, rest...), Project: true}, nil
}

func familyRepo(f forgeapi.Family, repo forgeapi.RepoRef) error {
	if repo.Family != forgeapi.FamilyUnknown && repo.Family != f {
		return link.ErrorOf(transport.Local(codes.RepoRefInvalid, "repository reference belongs to another family"))
	}
	return forgeapi.ValidateSelector(f, repo.Selector)
}

// served is op's entry on this client's product and the row its variant
// starts on, false where the product carries none it serves.
func (x *Conn) served(op Op) (*spec.Entry, spec.Row, bool) {
	product := x.base.Product()
	for i := range spec.Table {
		e := &spec.Table[i]
		if e.Method != op.method || e.Package != op.pkg || e.Product != product {
			continue
		}
		if e.Support != spec.Supported || len(e.Variants) == 0 {
			return nil, spec.Row{}, false
		}
		row, ok := e.Row(e.Variants[0].Row)
		return e, row, ok
	}
	return nil, spec.Row{}, false
}

// request is the request call makes of row: its route with call's segments
// and its declared query keys, or the local refusal of a call the row does
// not admit.
func request(op string, row *spec.Row, call *Call, into any) (*transport.Request, *transport.Failure) {
	for key := range call.Query {
		if !slices.Contains(row.Query, key) {
			return nil, local(op, "this operation's row declares no such query key")
		}
	}
	method, template, _ := strings.Cut(row.Name, " ")
	var parts []transport.Part
	next := 0
	for piece := range strings.SplitSeq(strings.TrimPrefix(template, "/"), "/") {
		parts = append(parts, transport.Literal("/"))
		if !strings.HasPrefix(piece, "{") || !strings.HasSuffix(piece, "}") {
			parts = append(parts, transport.Literal(piece))
			continue
		}
		if next == len(call.Segments) {
			break
		}
		switch {
		case call.Project && next == 0:
			parts = append(parts, transport.ProjectPath(call.Segments[next]))
		case slices.Contains(call.Names, next):
			parts = append(parts, transport.Name(call.Segments[next]))
		case slices.Contains(call.Refs, next):
			parts = append(parts, transport.Ref(call.Segments[next]))
		default:
			parts = append(parts, transport.Segment(call.Segments[next]))
		}
		next++
	}
	if next != strings.Count(template, "{") || next != len(call.Segments) {
		return nil, local(op, "the call's segments do not fill this operation's route")
	}
	path, err := transport.BuildPath(parts...)
	if fe, ok := errors.AsType[*transport.Failure](err); ok {
		fe.Op = op
		return nil, fe
	}
	return &transport.Request{
		Op: op, Method: method, Built: path, Query: call.Query, Into: into, Answers: call.Answers, Problem: call.Problem,
		Body: call.Body, Secrets: call.Secrets,
	}, nil
}

func local(op, message string) *transport.Failure {
	fe := transport.Local(codes.RequestInvalid, message)
	fe.Op = op
	return fe
}

// errorOf is err as the root answers it: a transport failure turned into its
// *forgeapi.Error, any other error as it came.
func errorOf(err error) error {
	if fe, ok := errors.AsType[*transport.Failure](err); ok && fe == err {
		return link.ErrorOf(fe)
	}
	return err
}

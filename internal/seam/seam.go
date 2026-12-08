// Package seam is how an extension package of this module reaches the base.
// Every exchange it sends is a row of the one spec table, built from that
// row's route and declared keys alone, sent through the client's own
// transport, and answered as nil, a *forgeapi.Error or a context error.
package seam

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"

	"github.com/cplieger/forgeapi/v4"
	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/link"
	"github.com/cplieger/forgeapi/v4/internal/spec"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// Conn is an extension's handle on one client's connection. Only [Of]
// makes one.
type Conn struct {
	client *forgeapi.Client
	base   link.Conn
}

// Of is c's connection.
func Of(c *forgeapi.Client) *Conn { return &Conn{client: c, base: link.ConnOf(c)} }

// Op is one extension operation of the spec table. [Lookup] is its only
// constructor.
type Op struct{ method, name string }

// Lookup is the operation the spec table holds under the method name name,
// called only from an extension package's generated zz_ops.go. It panics on
// a name no extension entry holds, so a missing row fails every test of the
// package at init.
func Lookup(name string) Op {
	for i := range spec.Table {
		if e := &spec.Table[i]; e.Method == name && e.Package != "" {
			return Op{method: e.Method, name: e.Op()}
		}
	}
	panic("seam: the spec table holds no extension operation " + name)
}

// Call is what an extension says about one exchange. The row holds the
// method, the route, the pool, the price and the credential, redirect and
// replay policies.
type Call struct {
	// Query holds only keys the row declares; any other is refused
	// [forgeapi.CodeRequestInvalid] with nothing sent.
	Query url.Values
	// Segments fill the row's route placeholders in order, each checked and
	// escaped as one path segment; a count other than the route's is
	// refused [forgeapi.CodeRequestInvalid] with nothing sent.
	Segments []string
	// Answers are the statuses of 300 or more the extension reads as an
	// answer rather than as the base's refusal.
	Answers []int
}

// Answer is one exchange's answer: its status, and the exchange's quoter
// behind [Answer.Quote] and [Answer.Refuse].
type Answer struct {
	resp   *transport.Response
	refuse func(code string, said transport.Quoted) *transport.Failure
	Status int
}

// Words is an error's text: library words ([Say]) or the forge's through
// its exchange's quoter ([Answer.Quote]).
type Words struct{ q transport.Quoted }

// Say is library words. text must be a constant expression, which the
// module's sink guard holds.
func Say(text string) Words { return Words{q: transport.Own(text)} }

// Quote is text of this exchange's answer with the exchange's secrets
// redacted, on one line and bounded.
func (a Answer) Quote(text string) Words { return Words{q: a.resp.Quote(text)} }

// Refuse is the extension's own refusal of a status it read as an answer:
// code, which must be a root Code* constant [codes.Answered] gives a kind,
// at that kind, with the answer's status and figures, words as its message
// and the row's Needs column as [forgeapi.Error.Needs].
func (a Answer) Refuse(code string, words Words) *forgeapi.Error {
	e, _ := link.ErrorOf(a.refuse(code, words.q)).(*forgeapi.Error)
	return e
}

// Support is op's verdict on this client and the evidence behind it, from
// what the client holds; it sends nothing. A row under a version floor
// answers [forgeapi.SupportUnknown] until a read of the instance's version
// answered, with the held refusal's evidence, its Needs among it.
func (x *Conn) Support(op Op) (forgeapi.Support, forgeapi.Evidence) {
	s, ev, _ := x.verdict(op)
	return s, ev
}

// Require is [Conn.Support]'s verdict as a refusal, nil where op is served:
// [forgeapi.KindUnsupported] with [forgeapi.CodeCapabilityUnsupported], or
// the held version refusal or failure itself. It sends nothing.
func (x *Conn) Require(ctx context.Context, op Op) error {
	s, ev, held := x.verdict(op)
	switch {
	case s == forgeapi.SupportYes:
		return nil
	case held != nil:
		return link.ErrorOf(held)
	}
	return x.refuse(ctx, op, s, ev)
}

// verdict is op's support, its evidence and, while the version state
// decides it, the refusal or failure held beside it.
func (x *Conn) verdict(op Op) (forgeapi.Support, forgeapi.Evidence, *transport.Failure) {
	_, row, ok := x.served(op)
	if !ok {
		return forgeapi.SupportNo, forgeapi.Evidence{Source: forgeapi.EvidenceDefault, Detail: "this library carries no such operation for this product"}, nil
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

// Read sends op's row on this client as a read and decodes its answer into
// into: a 2xx answer, or one at a status call lists. Any other status is the
// base's refusal. A row under a version floor reads the instance's version
// first where the held state is due, and is refused below the floor with
// nothing of its own sent. It answers nil, a *forgeapi.Error or a context
// error.
func (x *Conn) Read(ctx context.Context, op Op, call Call, into any) (Answer, error) {
	e, row, ok := x.served(op)
	if !ok {
		return Answer{}, x.Require(ctx, op)
	}
	if row.Document || row.Exchange != spec.ExchangeRead && row.Exchange != spec.ExchangePreflight {
		return Answer{}, link.ErrorOf(local(e.Op(), "this operation's row is not a REST read"))
	}
	req, fe := request(e.Op(), &row, &call, into)
	if fe != nil {
		return Answer{}, link.ErrorOf(fe)
	}
	if floor := x.floor(&row); floor != "" {
		var version string
		var err error
		if ctx, version, err = x.base.Version(ctx); err != nil {
			return Answer{}, errorOf(err)
		}
		if !spec.VersionAtLeast(version, floor) {
			return Answer{}, x.refuse(ctx, op, forgeapi.SupportNo, below(floor))
		}
	}
	resp, err := x.base.Send(ctx, e.Variants[0].Name, row.Name, req)
	if err != nil {
		return Answer{}, errorOf(err)
	}
	wire := x.base.Wire()
	return Answer{Status: resp.Status, resp: resp, refuse: func(code string, said transport.Quoted) *transport.Failure {
		fe := wire.FailQuoted(ctx, req.Op, transport.REST(req.Method), resp, code, codes.Answered[code], said)
		for _, need := range row.Needs {
			fe.Needs = append(fe.Needs, transport.Own(need))
		}
		return fe
	}}, nil
}

// served is op's entry on this client's product and the row its variant
// starts on, false where the product carries none it serves.
func (x *Conn) served(op Op) (*spec.Entry, spec.Row, bool) {
	product := x.base.Product()
	for i := range spec.Table {
		e := &spec.Table[i]
		if e.Method != op.method || e.Product != product {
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
		parts = append(parts, transport.Segment(call.Segments[next]))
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
	return &transport.Request{Op: op, Method: method, Built: path, Query: call.Query, Into: into, Answers: call.Answers}, nil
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

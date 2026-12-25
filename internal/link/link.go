// Package link carries the root's conversions to the module's packages the
// root imports, which cannot import it back.
package link

import (
	"context"
	"encoding/json"
	"log/slog"
	"reflect"

	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// Conn is one client's connection as the seam sends on it. Only the root
// implements it.
type Conn interface {
	// Wire is the client's transport.
	Wire() *transport.Conn
	// Product is the spec column whose rows the client sends.
	Product() spec.Product
	// Held is the instance version last held, whether a read answered it
	// in the state held now, and a copy of the refusal or failure held
	// beside it. It sends nothing.
	Held() (version string, read bool, held *transport.Failure)
	// Version is the instance's version for a read that depends on it, read
	// first where the held state is due, with the context the caller opens
	// its own call on.
	Version(ctx context.Context) (context.Context, string, error)
	// Send opens req.Op's call as variant and sends req declared as its row
	// named row, as the client's own reads are sent: on GitHub, after the
	// connection's versions read.
	Send(ctx context.Context, variant, row string, req *transport.Request) (*transport.Response, error)
	// SendAsApp opens req.Op's call as variant and sends req declared as row
	// on the App JWT transport of the creds App source whose acquisition the
	// client last admitted, with no versions read or pin, and answers that
	// source's installation id. A client holding none refuses req as an
	// invalid request with nothing sent.
	SendAsApp(ctx context.Context, variant, row string, req *transport.Request) (*transport.Response, int64, error)
	// List opens req.Op's call as variant and sends req as one page of a
	// GitHub or GitLab REST list declared as its row named row, under opts, a
	// []forgeapi.ListOption, its continuation naming scope beside the
	// operation and the options; runs says the list is of runs, which alone
	// takes a run state. decode reads a page's answer. It answers the
	// continuation and the page's partial marker, a *forgeapi.Partial or nil.
	List(ctx context.Context, variant, row, scope string, runs bool, opts any, req *transport.Request, decode func(*transport.Response) (PageRows, error)) (next string, partial any, err error)
	// FreshVersion is a GitLab instance's version read now as the own
	// preflight of variant's operation, never the held one, for a write whose request
	// the version chooses: the held refusal or failure inside its window with
	// nothing sent, and "" with nothing sent on gitlab.com, which runs
	// GitLab's newest release. Any other family refuses it with nothing sent.
	FreshVersion(ctx context.Context, variant string) (string, error)
	// Document sends req, a GraphQL document the seam built, as variant's
	// row named row through the client's own document route, and answers
	// its envelope, or the failure no envelope answers: a throttle, the
	// transport's own, a body that is no envelope, a request refused with
	// no data.
	Document(ctx context.Context, variant, row string, req *transport.Request) (Envelope, error)
	// DocumentFailure is the base's mapping of req's envelope errors on the
	// family: its throttle, its denial, else the first entry quoted.
	DocumentFailure(ctx context.Context, req *transport.Request, env *Envelope) error
	// MovedRepo is the repository a document named by name and id, a
	// *forgeapi.Repository.
	MovedRepo(name string, id int64) any
	// MovedError is fe, a move refusal, carrying to, a *forgeapi.Repository
	// or nil, as its new home.
	MovedError(fe *transport.Failure, to any) error
	// ErrOf is err as the client answers its own methods' errors: a
	// *forgeapi.Error as its own copy, carrying the client's posture.
	ErrOf(err error) error
	// Run is w as the root decodes a GitHub workflow run: a forgeapi.Run.
	Run(w *githubwire.WorkflowRun) any
	// Repo is w as the root decodes a GitHub repository record, a
	// forgeapi.Repository, and whether the record names one it answers.
	Repo(w *githubwire.RestRepo) (any, bool)
	// Owner is w as the root decodes a GitHub account: a forgeapi.Owner.
	Owner(w *githubwire.RestAccount) any
	// ActorKind is a GitHub Actor's __typename as the root decodes an
	// author's kind: a forgeapi.AccountKind.
	ActorKind(typename string) any
	// Unmapped counts and logs value, read in field, as an enumeration
	// member outside its mapping table.
	Unmapped(field transport.Quoted, value string)
	// Partial is a counted *forgeapi.Partial for reason, a
	// forgeapi.PartialReason, with fetched rows read.
	Partial(reason, fetched int) any
	// MergeAsync sends req, a GitHub merge-async write the seam built from
	// variant's row named row, and maps its answer as the base's merge
	// does: a 409's pending request compared with sent, and a ticket bound
	// to sent's repository id and pull request. It answers a
	// forgeapi.MergeOutcome.
	MergeAsync(ctx context.Context, variant, row string, req *transport.Request, sent *AsyncSent) (any, error)
	// Ticket is merge ticket t's handle and repository id where this
	// connection minted it for pull request pr, else its refusal.
	Ticket(pr int, t string) (Ticket, error)
	// MergeResult sends req, GitHub's result read of ticket t for pull
	// request pr built from variant's row named row, and maps its answer
	// as the base's does, follow reading the pull request's state, a
	// forgeapi.PRState, where the answer rests on it. It answers a
	// forgeapi.MergeOutcome.
	MergeResult(ctx context.Context, variant, row string, req *transport.Request, pr int, t string, follow func(context.Context) (any, error)) (any, error)
	// StatesNext reports whether resp, req's answer at page of a
	// page-numbered GitLab list, states a page after it, refused
	// answer_mismatch where it states no verdict a walk can follow.
	StatesNext(ctx context.Context, req *transport.Request, resp *transport.Response, page int) (bool, error)
}

// AsyncSent is what one merge-async request asked: its head, its method,
// empty where it sent none, its action, and the repository id and pull
// request a ticket from its answer is bound to.
type AsyncSent struct {
	Head    string
	Method  string
	Action  string
	ForgeID int64
	PR      int
}

// Ticket is a merge ticket's handle and the repository id it is bound to.
type Ticket struct {
	UUID    string
	ForgeID int64
}

// Envelope is a document's answer: its response, its data member as sent,
// empty where it was absent and "null" where it was spelled so, and its
// errors.
type Envelope struct {
	Resp   *transport.Response
	Data   json.RawMessage
	Errors []DocError
}

// DocError is one envelope error: its message, GitHub's type or GitLab's
// extension code, and its path as names and indices joined by ".".
type DocError struct {
	Message string
	Type    string
	Path    string
}

// AppWired is a creds acquisition: AppWire is the App JWT transport of the
// App source that minted its token, nil for any other source.
type AppWired interface {
	AppWire() *transport.Conn
}

// PageRows is what a list page's answer held.
type PageRows struct {
	// Window is the count the forge states for a route that serves at most
	// a window of it, nil for any other route.
	Window *int
	// Answered is how many rows the forge's page held before any was
	// dropped.
	Answered int
}

type peekKey struct{}

// Peeking is ctx marked so a creds App or App JWT source's Acquire answers,
// sending and signing nothing, an acquisition with no token carrying the
// facts the source holds before any token, or nil where they name no account.
func Peeking(ctx context.Context) context.Context { return context.WithValue(ctx, peekKey{}, true) }

// Peeked reports whether ctx is [Peeking]'s.
func Peeked(ctx context.Context) bool {
	peek, _ := ctx.Value(peekKey{}).(bool)
	return peek
}

// ConnOf is the Conn of c, a *forgeapi.Client. The root sets it at init.
var ConnOf func(c any) Conn

// ListSettings is opts, a []forgeapi.ListOption, resolved as every list
// resolves them, or the refusal a list answers them with. The root sets it
// at init.
var ListSettings func(opts any) (transport.ListSettings, error)

// ErrorOf turns a transport failure into the root's error: nil for nil, else
// a *forgeapi.Error. The root sets it at init.
var ErrorOf func(*transport.Failure) error

// DestinationAtRest digests conn, a forgeapi.Connection, under opts, its
// []forgeapi.Option, as a stored credential binds its destination: what
// DestinationOf compares, with the containment hashed unkeyed so the digest is
// the same in every process, or DestinationOf's refusal. The digest can
// confirm a guessed proxy password or header offline, so it is stored only
// sealed. The root sets it at init.
var DestinationAtRest func(conn, opts any) ([32]byte, error)

// AppConnection refuses conn, a forgeapi.Connection, under opts, its
// []forgeapi.Option, where Open would refuse it under a GitHub App
// credential, sending nothing. The root sets it at init.
var AppConnection func(conn, opts any) error

// CoreAt is the base a credential core sends under.
type CoreAt int

// The CoreAt members.
const (
	// CoreWeb sends under the connection's web base, where an OAuth issuer
	// serves its form endpoints.
	CoreWeb CoreAt = iota + 1
	// CoreAPI sends under the connection's API root.
	CoreAPI
)

// Core opens a transport over conn, a forgeapi.Connection, under opts, its
// []forgeapi.Option, for a credential's own exchanges: the connection's
// containment, family and counters, cred as its credential (nil sends none),
// and no detection. It refuses what DestinationOf refuses, a connection
// setting Credential or Anonymous, and one whose family is unknown, with
// nothing sent. The caller closes the answer. The root sets it at init.
var Core func(conn, opts any, cred transport.Credential, at CoreAt) (*transport.Conn, error)

// FakeInstance is an option, a forgeapi.Option, giving a client or a
// credential source an instance identity no other answer of FakeInstance in
// the process gives. It appends a path of its own to the instance identity
// and leaves the web base URL unchanged. Accounts are process-wide and keyed by instance, so a test fake passing
// one to all its clients shares no account and no hold with another fake.
// Only a test fake calls it. The root sets it at init.
var FakeInstance func() any

// WireTap is an option, a forgeapi.Option, that tells tap of every
// invocation of the wire the client's transport builds. Only
// internal/livetap calls it. The root sets it at init.
var WireTap func(tap func(transport.WireRecord)) any

// Observers answers the logger and the counters opts, a []forgeapi.Option,
// resolve to, the logger [slog.Default] where none is set, for a package
// that opens no connection. The root sets it at init.
var Observers func(opts any) (*slog.Logger, transport.Counters)

// CredsPath is package creds' import path. The root reads an Acquisition's
// token, and a source's account before any token, only from a type declared
// there.
const CredsPath = "github.com/cplieger/forgeapi/v3/creds"

// Sealed reports whether v is package creds' unexported acquisition, the one
// Acquisition whose token a client or a git credential helper reads: no other
// package can name, build or embed it, so renaming the type ends every client
// of a creds source.
func Sealed(v any) bool {
	t := reflect.TypeOf(v)
	return t != nil && t.PkgPath() == CredsPath && t.Name() == "acquisition"
}

// AppJWTSealed is a creds acquisition: AppJWT reports whether its token is a
// GitHub App's own JWT, which authenticates to the API alone.
type AppJWTSealed interface {
	AppJWT() bool
}

// IsAppJWT reports whether v, a [Sealed] acquisition, holds a GitHub App's own
// JWT.
func IsAppJWT(v any) bool {
	j, ok := v.(AppJWTSealed)
	return ok && j.AppJWT()
}

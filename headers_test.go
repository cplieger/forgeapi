package forgeapi_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/masked"
)

// The three writer sets whose UNION is [forgeapi.ReservedHeaders], split by who
// writes each name and by whether this tree can be observed writing it yet.
//
// Nothing derives them from the source, because proving that NO code anywhere in a
// module writes a header is an unbounded claim over Go's syntax. The observation
// below reads an OUTPUT instead, which cannot have a blind spot: a header reaching
// the server is in the arriving set by construction.
var (
	// libraryHeadersOnEveryRequest are the names this library's own request
	// builder writes on every request it makes, the credential injection among
	// them, so deleting that injection moves the observed set.
	libraryHeadersOnEveryRequest = []string{"Accept", "Authorization", "User-Agent"}
	// libraryHeadersOnARequestWithABody is what it adds where the request
	// carries one.
	libraryHeadersOnARequestWithABody = []string{"Content-Type"}
	// libraryHeadersOneFamilySendsUnderItsOwnPrecondition is the API-version pin,
	// which the GitHub family sends and this observation cannot reach: it rides
	// every request on a connection whose instance has ECHOED the version this
	// library pins, and nothing else, so an observation of the first request to a
	// server that has echoed nothing correctly sees none. It is observable, and
	// observed, at that family's own grain, in both arms: github's
	// TestTheVersionPinRidesEveryRequestOnceTheInstanceEchoedIt reads it arriving on
	// the second request and absent from the first, and
	// TestTheVersionPinIsWithheldFromAnInstanceThatNamedAnotherVersion reads it
	// withheld from an instance answering under another version.
	libraryHeadersOneFamilySendsUnderItsOwnPrecondition = []string{"X-GitHub-Api-Version"}
	// libraryHeadersOnARevalidatingRead are the two request validators, which the
	// read cache writes on a read whose earlier answer it holds: one of them per
	// read, the entity tag where the instance sent one and the date otherwise.
	libraryHeadersOnARevalidatingRead = []string{
		"If-Modified-Since",
		"If-None-Match",
	}
)

// stackHeadersThatArrive and stackHeadersThatNeverStick are the other half of
// [forgeapi.ReservedHeaders]: what Go's HTTP stack controls itself, whatever the
// request carries. Both are facts about net/http rather than about this module.
//
// That half is THREE PLUS TWO rather than a count of five, and the split is measured
// on go1.27 by the test below. Accept-Encoding, Content-Length and User-Agent ARRIVE
// as header-map entries, so the observation holds them directly. The other three
// never arrive as headers at all, and all three are named because the reason differs
// for one of them: Host and Transfer-Encoding reach a server as r.Host and
// r.TransferEncoding, which the test witnesses positively, while Connection reaches
// it as neither and is reserved by its stated reason alone, a hop-by-hop name the
// stack owns. A caller setting any of the three would be silently ignored rather
// than honoured, which is what [forgeapi.CodeHeaderReserved] exists to refuse.
var (
	stackHeadersThatArrive     = []string{"Accept-Encoding", "Content-Length", "User-Agent"}
	stackHeadersThatNeverStick = []string{"Connection", "Host", "Transfer-Encoding"}
)

// libraryHeadersOnAProxyTunnel is what the transport writes on a proxy's tunnel
// request alone, from [forgeapi.Connection.ProxyUsername] and ProxyPassword:
// the observation below sees it arrive at no forge, and the transport's own
// tests see it arrive at the proxy.
var libraryHeadersOnAProxyTunnel = []string{"Proxy-Authorization"}

// stackHeadersThatMakeARequestReplayable are the names on which Go's transport
// resends a request after a failure that may follow delivery (isReplayable in
// net/http/request.go), so one set connection-wide would let a write be sent twice.
var stackHeadersThatMakeARequestReplayable = []string{"Idempotency-Key", "X-Idempotency-Key"}

// headersBothHalvesWrite is the OVERLAP between the library's names and the stack's,
// because one name is written by both: net/http supplies a default User-Agent on a
// request that carries none, and this library writes its own. So the slices are
// overlapping writer sets whose union is the reserved list, never a partition of it.
//
// It is a variable rather than a remark because canonical() compacts: without an
// assertion of its own the overlap collapses before the union check, and a name
// deleted from one half is then a green run. Measured on the tree that carried only
// the union check: deleting User-Agent from the library's half left the suite green.
var headersBothHalvesWrite = []string{"User-Agent"}

// forgeAuthenticationHeaders are the names neither half writes: the ones a
// forge reads as a credential or an impersonation (GitLab's PRIVATE-TOKEN,
// JOB-TOKEN and session cookie, docs.gitlab.com/api/rest/authentication; the
// Sudo header GitLab and the Gitea family's sudo middleware honour). A
// connection carrying one would act as an account the library never paces.
var forgeAuthenticationHeaders = []string{"Cookie", "Private-Token", "Job-Token", "Sudo"}

// probeCredential is the credential source the observation drives the client with.
// Injection is mandatory, and the token is what the arriving Authorization header is
// built from, so a builder that stops injecting it moves the observed set.
type probeCredential struct{}

func (probeCredential) Token(context.Context) (string, error) { return "observation-placeholder", nil }
func (probeCredential) Kind() forgeapi.CredKind               { return forgeapi.CredKindStatic }
func (probeCredential) State() forgeapi.CredState             { return forgeapi.CredValid }

// TestReservedHeadersHoldTheHeadersThatArrive drives real requests through THIS
// LIBRARY's own request builder to an httptest server and holds
// [forgeapi.ReservedHeaders] to the header set that ARRIVES, which is the one
// instrument that can hold both halves of that list at once.
//
// What it proves, stated as a union rather than as a partition because one header is
// written by both halves. The reserved list is exactly the union of the writer sets
// this file names, with no third name and none missing; the overlap between them is
// exactly headersBothHalvesWrite, which is what holds each half's membership once
// canonical() has compacted the union. The set that arrives at the instance is
// exactly the library's own names for that request shape plus the stack's, so
// deleting the credential injection, the accept header or the consumer-header loop
// from the builder fails this test rather than passing quietly. Two of the three
// names that never arrive as headers reach the server through their own fields,
// which is what makes "a caller setting this would be ignored" a measured claim.
//
// What it still cannot prove: the API-version pin, whose variable names the two
// cases in the github package that observe it arriving and being withheld, cannot
// arrive HERE, because its precondition is a version echo this server never sends.
// The validators arrive on a second read through a server that sent one.
func TestReservedHeadersHoldTheHeadersThatArrive(t *testing.T) {
	reserved := canonical(forgeapi.ReservedHeaders())
	union := canonical(slices.Concat(
		libraryHeadersOnEveryRequest,
		libraryHeadersOnARequestWithABody,
		libraryHeadersOneFamilySendsUnderItsOwnPrecondition,
		libraryHeadersOnARevalidatingRead,
		stackHeadersThatArrive,
		stackHeadersThatNeverStick,
		libraryHeadersOnAProxyTunnel,
		stackHeadersThatMakeARequestReplayable,
		forgeAuthenticationHeaders,
	))
	if !slices.Equal(reserved, union) {
		t.Errorf("ReservedHeaders() = %v, want %v: the reserved list is the UNION of the writer sets this file names and the forges' own authentication headers", reserved, union)
	}
	if overlap, want := headersInBothHalves(), canonical(headersBothHalvesWrite); !slices.Equal(overlap, want) {
		t.Errorf("the names this library and the stack both write = %v, want %v: the union above compacts, so without this a name leaving one half changes nothing there", overlap, want)
	}

	for _, test := range []struct {
		name string
		// validator is what the server answers with, so a second read revalidates.
		validator string
		// proxied sends the request through a tunnelling proxy, with proxy
		// credentials.
		proxied bool
		call    func(context.Context, *forgeapi.Client) error
		// wantArriving is the canonical header set the server must see, in
		// full: an extra name is a header nothing on the reserved list
		// accounts for, and a missing one is a name the builder stopped
		// sending. Both cases DERIVE it from the slices above rather than
		// restating them beside themselves.
		wantArriving []string
	}{
		{
			name: "a_read_carries_no_body",
			call: func(ctx context.Context, c *forgeapi.Client) error {
				_, err := c.Whoami(ctx)
				return err
			},
			wantArriving: slices.Concat(
				libraryHeadersOnEveryRequest,
				headersWithout(stackHeadersThatArrive, "Content-Length"),
			),
		},
		{
			name: "a_read_revalidating_an_entity_tag", validator: "ETag",
			call: whoamiTwice,
			wantArriving: slices.Concat(
				libraryHeadersOnEveryRequest,
				[]string{"If-None-Match"},
				headersWithout(stackHeadersThatArrive, "Content-Length"),
			),
		},
		{
			name: "a_read_revalidating_a_date", validator: "Last-Modified",
			call: whoamiTwice,
			wantArriving: slices.Concat(
				libraryHeadersOnEveryRequest,
				[]string{"If-Modified-Since"},
				headersWithout(stackHeadersThatArrive, "Content-Length"),
			),
		},
		{
			name: "a_read_through_a_proxy_with_credentials", proxied: true,
			call: func(ctx context.Context, c *forgeapi.Client) error {
				_, err := c.Whoami(ctx)
				return err
			},
			wantArriving: slices.Concat(
				libraryHeadersOnEveryRequest,
				headersWithout(stackHeadersThatArrive, "Content-Length"),
			),
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var (
				arrived  []string
				host     string
				transfer []string
			)
			srv := httptest.NewServer(answeringVersion(func(w http.ResponseWriter, r *http.Request) {
				names := make([]string, 0, len(r.Header))
				for name := range r.Header {
					names = append(names, name)
				}
				arrived = canonical(names)
				host = r.Host
				transfer = r.TransferEncoding
				w.Header().Set("Content-Type", "application/json")
				switch test.validator {
				case "ETag":
					w.Header().Set("ETag", `"observed"`)
				case "Last-Modified":
					w.Header().Set("Last-Modified", "Wed, 25 Oct 2023 19:17:59 GMT")
				}
				if _, err := io.WriteString(w, `{"id":42,"login":"observed"}`); err != nil {
					t.Errorf("Setup: writing the response: %v", err)
				}
			}))
			defer srv.Close()

			conn := forgeapi.Connection{WebBaseURL: srv.URL, Credential: probeCredential{}}
			opts := []forgeapi.Option{
				forgeapi.WithWireTransport(srv.Client().Transport),
				forgeapi.WithPlaintextHTTP(true),
				forgeapi.WithPrivateAddresses(true),
				forgeapi.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
			}
			var proxy *connectProxy
			if test.proxied {
				proxy = startConnectProxy(t, srv.Listener.Addr().String())
				conn = forgeapi.Connection{
					WebBaseURL: srv.URL, Proxy: proxy.url,
					ProxyUsername: "forge-client", ProxyPassword: masked.NewSecret("observation-placeholder"),
					Credential: probeCredential{},
				}
				opts = opts[1:]
			}
			client, err := forgeapi.Open(context.Background(), pin(conn, forgeapi.FamilyGitea), opts...)
			if err != nil {
				t.Fatalf("Setup: forgeapi.Open(%q): %v", srv.URL, err)
			}
			if err := test.call(t.Context(), client); err != nil {
				t.Fatalf("Setup: driving one request through the library's own builder: %v", err)
			}
			if proxy != nil && len(proxy.targets()) == 0 {
				t.Fatal("Setup: the proxied read reached the server with no tunnel through the proxy")
			}

			if !slices.Equal(arrived, canonical(test.wantArriving)) {
				t.Errorf("headers arriving at the instance = %v, want %v: this is the derived set the reserved list is held to, so a difference is either a name to add to that list or a builder that stopped writing one", arrived, canonical(test.wantArriving))
			}
			for _, name := range arrived {
				if !slices.Contains(reserved, name) {
					t.Errorf("header %q arrives at the instance and ReservedHeaders() does not hold it: a consumer could set it through Connection.Headers and have it silently overridden, which is what the denylist exists to refuse", name)
				}
			}
			for _, name := range stackHeadersThatNeverStick {
				if key := textproto.CanonicalMIMEHeaderKey(name); slices.Contains(arrived, key) {
					t.Errorf("header %q arrives as a header-map entry, want it not to: it is on the reserved list because the stack consumes it rather than sending it, and a name that does arrive is held by the equality above instead", name)
				}
			}
			if host == "" {
				t.Error("r.Host is empty, want the request's authority: Host is on the reserved list because it reaches a server through this field rather than as a header, and a caller setting the header would be ignored")
			}
			if slices.Contains(transfer, "chunked") {
				t.Errorf("r.TransferEncoding = %v, want no chunked entry: this library holds a request body rather than streaming it, so the length is always known", transfer)
			}
		})
	}
}

// TestAConsumerHeaderArrivesBesideTheLibrarysOwn holds the other half of the
// denylist's purpose: a name the list does NOT hold passes through to the instance
// the connection names, which is what makes the list a denylist rather than an
// allowlist.
func TestAConsumerHeaderArrivesBesideTheLibrarysOwn(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(answeringVersion(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		if _, err := io.WriteString(w, `{"id":42,"login":"observed"}`); err != nil {
			t.Errorf("Setup: writing the response: %v", err)
		}
	}))
	defer srv.Close()

	conn := forgeapi.Connection{
		WebBaseURL: srv.URL,
		Headers:    []forgeapi.Header{{Name: "X-Gateway-Secret", Value: masked.NewSecret("gateway-literal")}},
		Credential: probeCredential{},
	}
	client, err := forgeapi.Open(context.Background(), pin(conn, forgeapi.FamilyGitea),
		forgeapi.WithWireTransport(srv.Client().Transport),
		forgeapi.WithPlaintextHTTP(true),
		forgeapi.WithPrivateAddresses(true),
		forgeapi.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
	)
	if err != nil {
		t.Fatalf("Setup: forgeapi.Open(%q): %v", srv.URL, err)
	}
	if _, err := client.Whoami(t.Context()); err != nil {
		t.Fatalf("Setup: Whoami: %v", err)
	}
	if want := "gateway-literal"; got.Get("X-Gateway-Secret") != want {
		t.Errorf("X-Gateway-Secret arriving at the instance = %q, want %q: a name the denylist does not hold passes through", got.Get("X-Gateway-Secret"), want)
	}
	if got.Get("Authorization") == "" {
		t.Error("Authorization arriving at the instance is empty, want the credential: the consumer's headers are applied after it and must not displace it")
	}
}

// TestAConnectionMutatedAfterConstructionDoesNotChangeWhatIsSent holds the header
// list to being COPIED rather than referenced, the way the CA and key material is: a
// caller keeps the backing array of the slice it passed, and an entry rewritten there
// after the constructor validated it would otherwise reach the wire under a name the
// constructor refuses, applied after the credential and so able to replace it.
func TestAConnectionMutatedAfterConstructionDoesNotChangeWhatIsSent(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(answeringVersion(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		if _, err := io.WriteString(w, `{"id":42,"login":"observed"}`); err != nil {
			t.Errorf("Setup: writing the response: %v", err)
		}
	}))
	defer srv.Close()

	headers := []forgeapi.Header{{Name: "X-Allowed", Value: masked.NewSecret("allowed")}}
	client, err := forgeapi.Open(context.Background(), pin(forgeapi.Connection{WebBaseURL: srv.URL, Headers: headers, Credential: probeCredential{}}, forgeapi.FamilyGitea),
		forgeapi.WithWireTransport(srv.Client().Transport),
		forgeapi.WithPlaintextHTTP(true),
		forgeapi.WithPrivateAddresses(true),
		forgeapi.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
	)
	if err != nil {
		t.Fatalf("Setup: forgeapi.Open(%q): %v", srv.URL, err)
	}
	headers[0] = forgeapi.Header{Name: "Authorization", Value: masked.NewSecret("token replacement")}
	if _, err := client.Whoami(t.Context()); err != nil {
		t.Fatalf("Setup: Whoami: %v", err)
	}
	if got.Get("Authorization") == "token replacement" {
		t.Error("Authorization arriving at the instance is the value written into the caller's slice after construction, want the credential's own: the connection's header list is validated once, so it is copied")
	}
	if got.Get("X-Allowed") != "allowed" {
		t.Errorf("X-Allowed arriving at the instance = %q, want %q: the copy is taken at construction", got.Get("X-Allowed"), "allowed")
	}
}

// headersInBothHalves returns the canonical names this library's own slices share
// with the stack's, which is the overlap the union check compacts away.
func headersInBothHalves() []string {
	library := canonical(slices.Concat(
		libraryHeadersOnEveryRequest,
		libraryHeadersOnARequestWithABody,
		libraryHeadersOneFamilySendsUnderItsOwnPrecondition,
		libraryHeadersOnAProxyTunnel,
	))
	stack := canonical(slices.Concat(stackHeadersThatArrive, stackHeadersThatNeverStick, stackHeadersThatMakeARequestReplayable))
	var both []string
	for _, name := range library {
		if slices.Contains(stack, name) {
			both = append(both, name)
		}
	}
	return both
}

// headersWithout returns names with one member dropped, compared in canonical case,
// so an expectation can be derived from a slice above rather than restated: a read
// carries no body, so the one stack name a body produces is not in its set.
func headersWithout(names []string, drop string) []string {
	key := textproto.CanonicalMIMEHeaderKey(drop)
	return slices.DeleteFunc(slices.Clone(names), func(name string) bool {
		return textproto.CanonicalMIMEHeaderKey(name) == key
	})
}

// canonical returns names in canonical MIME header case, sorted and deduplicated,
// which is the form HTTP compares them in and the form a set comparison needs.
func canonical(names []string) []string {
	keys := make([]string, 0, len(names))
	for _, name := range names {
		keys = append(keys, textproto.CanonicalMIMEHeaderKey(name))
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

// whoamiTwice is a read and its repeat, which a server that sent a validator sees
// revalidated.
func whoamiTwice(ctx context.Context, c *forgeapi.Client) error {
	if _, err := c.Whoami(ctx); err != nil {
		return err
	}
	_, err := c.Whoami(ctx)
	return err
}

// A header a forge reads as a credential or an impersonation, and one that makes
// Go's transport resend a request, is refused by name, in any case, on every
// family and on detection, by each constructor that takes a connection, before
// any request.
func TestTheForgesAuthenticationAndReplayHeadersAreRefusedBeforeAnyRequest(t *testing.T) {
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sent.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	opts := []forgeapi.Option{
		forgeapi.WithWireTransport(srv.Client().Transport),
		forgeapi.WithPlaintextHTTP(true),
		forgeapi.WithPrivateAddresses(true),
		forgeapi.WithLogger(slog.New(slog.DiscardHandler)),
	}
	entries := []struct {
		name string
		call func(forgeapi.Connection) error
	}{
		{name: "Open", call: func(conn forgeapi.Connection) error {
			conn.Credential = probeCredential{}
			client, err := forgeapi.Open(t.Context(), conn, opts...)
			if client != nil {
				client.Close()
			}
			return err
		}},
		{name: "DestinationOf", call: func(conn forgeapi.Connection) error {
			_, err := forgeapi.DestinationOf(conn, opts...)
			return err
		}},
		{name: "NewStaticSource", call: func(conn forgeapi.Connection) error {
			_, err := forgeapi.NewStaticSource(conn, masked.NewSecret("observation-placeholder"), opts...)
			return err
		}},
	}
	for _, name := range slices.Concat(forgeAuthenticationHeaders, stackHeadersThatMakeARequestReplayable) {
		for _, spelling := range []string{strings.ToUpper(name), strings.ToLower(name)} {
			for _, family := range []forgeapi.Family{forgeapi.FamilyUnknown, forgeapi.FamilyGitHub, forgeapi.FamilyGitLab, forgeapi.FamilyGitea} {
				for _, entry := range entries {
					err := entry.call(forgeapi.Connection{
						WebBaseURL: srv.URL,
						Headers:    []forgeapi.Header{{Name: spelling, Value: masked.NewSecret("an-account")}},
						Family:     family,
					})
					fe, ok := errors.AsType[*forgeapi.Error](err)
					if !ok || fe.Code != forgeapi.CodeHeaderReserved || !strings.Contains(fe.Message, spelling) {
						t.Errorf("%s(%v) carrying %q = %v, want %q naming the header", entry.name, family, spelling, err, forgeapi.CodeHeaderReserved)
					}
				}
			}
		}
	}
	if n := sent.Load(); n != 0 {
		t.Errorf("the refused connections sent %d requests, want none", n)
	}
}

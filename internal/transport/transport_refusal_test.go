package transport

import (
	"bytes"
	"context"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

func statedMapper(_ string, status int, header http.Header, member Member) Verdict {
	switch {
	case member.Error == "insufficient_scope":
		return Verdict{Kind: codes.KindForbidden, Code: codes.ScopeInsufficient, Needs: strings.Fields(member.Scope)}
	case header.Get("X-Needs") != "":
		return Verdict{Kind: codes.KindForbidden, Code: codes.ScopeInsufficient, Needs: []string{header.Get("X-Needs")}}
	case status == http.StatusServiceUnavailable:
		return Verdict{Kind: codes.KindTransient}
	case status == http.StatusNotFound:
		return Verdict{Kind: codes.KindNotFound}
	}
	return Verdict{Kind: codes.KindForbidden}
}

func refusingConn(t *testing.T, status int, body string) *Conn {
	t.Helper()
	return refusingConnWith(t, status, http.Header{}, body)
}

func refusingConnWith(t *testing.T, status int, header http.Header, body string, extra ...option) *Conn {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		maps.Copy(w.Header(), header)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if _, err := io.WriteString(w, body); err != nil {
			t.Errorf("Setup: writing the refusal: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	opts := testOptions()
	opts.Mapper = statedMapper
	return openConnWith(t, Config{WebBaseURL: srv.URL}, opts, append([]option{withRetries(0)}, extra...)...)
}

// TestARefusalCarriesTheLibrarysWordsForItsKind holds a refusal's message to the
// library's words for the kind it maps to, whatever the instance's message, RFC
// 6750 description or error code said, and a scope refusal's to those words and
// the labels it needs.
func TestARefusalCarriesTheLibrarysWordsForItsKind(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{
			name: "a_scope_refusal", status: http.StatusForbidden,
			body: `{"message":"Forbidden /repos/acme/private","error":"insufficient_scope","error_description":"the token lacks repo","scope":"repo"}`,
			want: ScopeText([]Quoted{own("repo")}),
		},
		{
			name: "another_refusal_with_a_message", status: http.StatusForbidden,
			body: `{"message":"Forbidden /repos/acme/private","error":"invalid_token","error_description":"the token expired"}`,
			want: RefusedText(codes.KindForbidden),
		},
		{
			name: "a_not_found_naming_its_path", status: http.StatusNotFound,
			body: `{"message":"Cannot GET /repos/acme/private"}`,
			want: RefusedText(codes.KindNotFound),
		},
		{
			name: "a_gateway_naming_its_upstream", status: http.StatusServiceUnavailable,
			body: `{"message":"upstream 10.0.0.7:8443 unreachable"}`,
			want: RefusedText(codes.KindTransient),
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := refusingConn(t, test.status, test.body)
			_, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
			var fe *Failure
			if !asError(err, &fe) {
				t.Fatalf("a read refused with %s = %v, want a *forgeapi.Error", test.body, err)
			}
			if fe.Message.String() != test.want {
				t.Errorf("a read refused with %s = message %q, want %q", test.body, fe.Message.String(), test.want)
			}
		})
	}
}

// TestARefusalOnARowDroppingAMemberReadsItsMessageAsAStringAlone holds what a
// mapper reads of a refusal on a row that drops a member: a string message as it
// came, and no other shape, whose members can be the answer's own; a row dropping
// none reads such a message as its JSON.
func TestARefusalOnARowDroppingAMemberReadsItsMessageAsAStringAlone(t *testing.T) {
	const object = `{"message":{"secret":"planted"},"error":"invalid_token","error_description":"the token expired"}`
	for _, test := range []struct {
		name    string
		body    string
		dropped []string
		want    string
	}{
		{name: "a_string_message", body: `{"message":"Forbidden","error_description":"the token expired"}`, dropped: []string{"secret"}, want: "Forbidden"},
		{name: "an_object_message", body: object, dropped: []string{"secret"}, want: ""},
		{name: "a_list_message", body: `{"message":[{"secret":"planted"}],"error":"invalid_token"}`, dropped: []string{"secret"}, want: ""},
		{name: "an_object_message_on_a_row_dropping_none", body: object, want: `{"secret":"planted"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := readRefusal(&Row{Name: "GET /repos/{id}", Dropped: test.dropped}, []byte(test.body))
			if got := r.instanceText(); got != test.want {
				t.Errorf("the message a mapper reads of %s = %q, want %q", test.body, got, test.want)
			}
		})
	}
}

// TestARefusalReadsATextPageAsNoJSONRatherThanUnread holds a mapper's Unread to
// a body that is a JSON document in form: a text page reading as a number with
// data after it, or as text that is not Unicode, is no refused JSON, so the
// status maps it.
func TestARefusalReadsATextPageAsNoJSONRatherThanUnread(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
		want bool
	}{
		{name: "a_repeated_member", body: `{"message":"a","message":"b"}`, want: true},
		{name: "a_json_document_not_unicode", body: " \n{\"message\":\"a\xffb\"}", want: true},
		{name: "a_list_with_data_after_it", body: `[1] [2]`, want: true},
		{name: "a_text_page_opening_with_a_number", body: "403 Forbidden\n"},
		{name: "a_text_page_not_unicode", body: "403 acc\xe8s refus\xe9\n"},
		{name: "a_text_page_opening_with_a_literal", body: "null pointer\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := readRefusal(&Row{}, []byte(test.body)).unread; got != test.want {
				t.Errorf("unread(%q) = %t, want %t", test.body, got, test.want)
			}
		})
	}
}

// What the mapper says the call needs reaches the caller from either half of the
// refusal it reads, the body's scope member or a header, each label kept only
// where it has a label's shape: a path, an address or the credential the
// request carried is dropped.
func TestARefusalCarriesWhatTheMapperSaysTheCallNeeds(t *testing.T) {
	for _, test := range []struct {
		header http.Header
		name   string
		body   string
		want   string
		absent string
	}{
		{
			name: "from_the_body", header: http.Header{},
			body: `{"error":"insufficient_scope","scope":"api read_api"}`, want: "api read_api",
		},
		{
			name: "from_a_header", header: http.Header{"X-Needs": {"pull_requests=write"}},
			body: `{"message":"Resource not accessible by personal access token"}`, want: "pull_requests=write",
		},
		{
			name: "a_granular_label", header: http.Header{"X-Needs": {"Merge Request: Read"}},
			body: `{}`, want: "Merge Request: Read",
		},
		{
			name: "a_granular_label_of_another_action", header: http.Header{"X-Needs": {"Container Registry Protection Tag Rule: Disable Two Factor"}},
			body: `{}`, want: "Container Registry Protection Tag Rule: Disable Two Factor",
		},
		{
			name: "a_granular_label_whose_resource_holds_a_hyphen", header: http.Header{"X-Needs": {"On-Demand DAST Scan: Create"}},
			body: `{}`, want: "On-Demand DAST Scan: Create",
		},
		{
			name: "not_a_granular_label_naming_no_action", header: http.Header{"X-Needs": {"Private project: Secretname"}},
			body: `{}`, want: "", absent: "Secretname",
		},
		{
			name: "not_a_granular_label_naming_no_resource", header: http.Header{"X-Needs": {"Secretname project: Read"}},
			body: `{}`, want: "", absent: "Secretname",
		},
		{
			name: "not_the_credential", header: http.Header{"X-Needs": {"transport-placeholder"}},
			body: `{}`, want: "",
		},
		{
			name: "not_a_path", header: http.Header{},
			body: `{"error":"insufficient_scope","scope":"repo /repos/acme/private 10.0.0.7:8443 forge.example.com"}`, want: "repo",
		},
		{
			name: "not_a_label_past_the_bound", header: http.Header{"X-Needs": {strings.Repeat("a", maxNeedBytes+1)}},
			body: `{}`, want: "",
		},
		{
			name: "nothing_where_the_mapper_names_nothing", header: http.Header{},
			body: `{"error":"forbidden","scope":"api"}`, want: "",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := refusingConnWith(t, http.StatusForbidden, test.header, test.body)
			_, err := c.Do(t.Context(), &Request{Op: "CreatePR", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
			var fe *Failure
			if !asError(err, &fe) {
				t.Fatalf("a read refused with %s = %v, want a *forgeapi.Error", test.body, err)
			}
			if quotedJoin(fe.Needs) != test.want {
				t.Errorf("a read refused with %s = Needs %q, want %q", test.body, quotedJoin(fe.Needs), test.want)
			}
			if test.absent != "" && strings.Contains(fe.Message.String(), test.absent) {
				t.Errorf("a read refused with %s = Message %q, want no %q", test.body, fe.Message, test.absent)
			}
		})
	}
}

// Every label GitLab's catalog can name fits the bound a label is kept under.
func TestEveryGitLabPermissionLabelFitsTheBound(t *testing.T) {
	for _, resource := range gitlabResources {
		for _, action := range gitlabActions {
			if label := resource + ": " + action; len(label) > maxNeedBytes {
				t.Errorf("label %q is %d bytes, over maxNeedBytes %d", label, len(label), maxNeedBytes)
			}
		}
	}
}

// A label in a label's shape that holds the credential the exchange carried is
// dropped from Needs and from the message, as a label of no shape is.
func TestARefusalNamesNoNeedHoldingTheCredential(t *testing.T) {
	const held = "held_scope_token"
	c := refusingConnWith(t, http.StatusForbidden, http.Header{}, `{"error":"insufficient_scope","scope":"api `+held+`"}`,
		withCredentialSource(heldCredential(held)))
	_, err := c.Do(t.Context(), &Request{Op: "CreatePR", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
	var fe *Failure
	if !asError(err, &fe) {
		t.Fatalf("a read refused for a scope = %v, want a *forgeapi.Error", err)
	}
	if got := quotedJoin(fe.Needs); got != "api" {
		t.Errorf("Needs = %q, want %q: the label holding the credential dropped", got, "api")
	}
	if strings.Contains(fe.Message.String(), held) {
		t.Errorf("Message = %q, want no %q", fe.Message, held)
	}
}

func TestOnlyTheOwnerStatusOfAnOwnerScopedRequestIsTheUnresolvedOwner(t *testing.T) {
	for _, test := range []struct {
		name        string
		status      int
		ownerStatus int
		kind        codes.Kind
		code        string
	}{
		{name: "the_owner_status", status: http.StatusNotFound, ownerStatus: http.StatusNotFound, kind: codes.KindNotFound, code: codes.OwnerUnresolved},
		{name: "another_status_under_an_owner", status: http.StatusForbidden, ownerStatus: http.StatusNotFound, kind: codes.KindForbidden},
		{name: "the_same_status_with_no_owner", status: http.StatusNotFound, kind: codes.KindNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := refusingConn(t, test.status, `{"message":"refused"}`)
			_, err := c.Do(t.Context(), &Request{Op: "ListRepos", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/repos", OwnerStatus: test.ownerStatus})
			var fe *Failure
			if !asError(err, &fe) || fe.Kind != test.kind || fe.Code != test.code || fe.Status != test.status {
				t.Errorf("Do(OwnerStatus %d) over %d = %v, want kind %v code %q at %d", test.ownerStatus, test.status, err, test.kind, test.code, test.status)
			}
		})
	}
}

// Retryable says whether another attempt may succeed, whatever kind the family's
// mapping gave the status: a throttle, a timeout and a server failure may pass.
func TestARefusalIsRetryableExactlyWhereAnotherAttemptCanSucceed(t *testing.T) {
	for _, test := range []struct {
		status    int
		retryable bool
	}{
		{status: http.StatusRequestTimeout, retryable: true},
		{status: http.StatusTooManyRequests, retryable: true},
		{status: http.StatusInternalServerError, retryable: true},
		{status: http.StatusBadGateway, retryable: true},
		{status: http.StatusServiceUnavailable, retryable: true},
		{status: http.StatusGatewayTimeout, retryable: true},
		{status: http.StatusBadRequest},
		{status: http.StatusUnauthorized},
		{status: http.StatusForbidden},
		{status: http.StatusNotFound},
		{status: http.StatusConflict},
		{status: http.StatusUnprocessableEntity},
	} {
		t.Run(http.StatusText(test.status), func(t *testing.T) {
			c := refusingConn(t, test.status, `{}`)
			_, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
			var fe *Failure
			if !asError(err, &fe) {
				t.Fatalf("a read refused with %d = %v, want a *forgeapi.Error", test.status, err)
			}
			if fe.Retryable != test.retryable {
				t.Errorf("a read refused with %d = retryable %v, want %v", test.status, fe.Retryable, test.retryable)
			}
		})
	}
}

func TestIsThrottledNamesTheInstancesThrottleAndNotThisLibrarysDeferral(t *testing.T) {
	throttled := refusalOf(t, openTestConn(t, Config{WebBaseURL: answeringStatus(t, http.StatusTooManyRequests)}))
	if !IsThrottled(throttled) {
		t.Errorf("IsThrottled(%v) = false, want true: the instance answered 429", throttled)
	}
	failed := refusalOf(t, openTestConn(t, Config{WebBaseURL: answeringStatus(t, http.StatusInternalServerError)}))
	if IsThrottled(failed) {
		t.Errorf("IsThrottled(%v) = true, want false: a 500 is no throttle", failed)
	}
	deferred := refusalOf(t, answeringConn(t, "ListPRs", "1", withMutationReserve(1)))
	if IsThrottled(deferred) {
		t.Errorf("IsThrottled(%v) = true, want false: a deferral is this library's own choice and sent nothing", deferred)
	}
}

func answeringStatus(t *testing.T, status int) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func refusalOf(t *testing.T, c *Conn) error {
	t.Helper()
	ctx := Call(t.Context(), "ListPRs")
	_, err := c.Do(ctx, &Request{Op: "ListPRs", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/x"})
	if err == nil {
		t.Fatal("Setup: the read = nil, want a refusal")
	}
	return err
}

// refusingCredential is a credential source that cannot produce a token, its
// refusal in the form the root's adapter hands a library-built error over.
type refusingCredential struct{}

func (refusingCredential) Token(context.Context) (string, error) {
	return "", &SourceRefusal{Failure: *Local(codes.ReconnectRequired, "the grant behind this credential was revoked")}
}
func (refusingCredential) Kind() credKind   { return credKindStatic }
func (refusingCredential) State() credState { return credValid }

func TestARefusalFromBeneathTheCallIsCarriedWithTheCallsOperationAndAnID(t *testing.T) {
	c := openTestConn(t, Config{WebBaseURL: "http://forge.example"}, withCredentialSource(refusingCredential{}))
	_, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
	var fe *Failure
	if !asError(err, &fe) {
		t.Fatalf("a read whose credential refused = %v, want a *forgeapi.Error", err)
	}
	if fe.Code != codes.ReconnectRequired {
		t.Errorf("the refusal = code %q, want the credential's own %q", fe.Code, codes.ReconnectRequired)
	}
	if fe.Op != "Whoami" {
		t.Errorf("the refusal = op %q, want %q", fe.Op, "Whoami")
	}
	if fe.DiagID == "" {
		t.Error("the refusal carries no diagnostic id, want one: the line it names is recorded beside it")
	}
}

// A source's refusal keeps the status of the forge's answer to the source's
// own request, while the read's line logs none, since the read was not sent,
// and no throttle among them reads as one the instance answered the read.
func TestASourceRefusalKeepsTheStatusOfTheSourcesRequest(t *testing.T) {
	for _, test := range []struct {
		name      string
		kind      codes.Kind
		status    int
		retryable bool
	}{
		{name: "a_401", kind: codes.KindUnauthorized, status: http.StatusUnauthorized},
		{name: "a_403", kind: codes.KindForbidden, status: http.StatusForbidden},
		{name: "a_404", kind: codes.KindNotFound, status: http.StatusNotFound},
		{name: "a_422", kind: codes.KindUpstream, status: http.StatusUnprocessableEntity},
		{name: "a_429", kind: codes.KindRateLimited, status: http.StatusTooManyRequests, retryable: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var buf bytes.Buffer
			refusal := &SourceRefusal{Failure: Failure{
				Code: codes.ReconnectRequired, Status: test.status, Source: true, Kind: test.kind,
				Retryable: test.retryable, Message: own("the forge refused the source's request"),
			}}
			c := openTestConn(t, Config{WebBaseURL: "http://forge.example"},
				withCredentialSource(sharingCredential{refusal: refusal}), withLogger(recordingLogger(&buf)))
			_, err := c.Do(t.Context(), whoami())
			var fe *Failure
			if !asError(err, &fe) {
				t.Fatalf("a read the source refused = %v, want a *Failure", err)
			}
			if !fe.Source || fe.Status != test.status || fe.Kind != test.kind || fe.Code != codes.ReconnectRequired || fe.Retryable != test.retryable {
				t.Errorf("the refusal = Source %t, Status %d, Kind %v, Code %q, Retryable %t, want Source true, Status %d, Kind %v, Code %q, Retryable %t",
					fe.Source, fe.Status, fe.Kind, fe.Code, fe.Retryable, test.status, test.kind, codes.ReconnectRequired, test.retryable)
			}
			if IsThrottled(err) {
				t.Error("IsThrottled = true, want false: the instance answered the read nothing")
			}
			if line := onlyRecord(t, &buf); line["status"] != float64(0) {
				t.Errorf("the read's line logged status %v, want 0: the read was not sent", line["status"])
			}
		})
	}
}

// Detection that established nothing must not say the instance lacks it: an
// instance with its evidence switched off may carry it.
func TestACapabilityRefusalSaysWhetherTheInstanceLacksItOrNothingCouldTell(t *testing.T) {
	for _, test := range []struct {
		name    string
		support Support
		absent  bool
	}{
		{name: "read_as_absent", support: SupportNo, absent: true},
		{name: "not_established", support: SupportUnknown},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := openTestConn(t, Config{WebBaseURL: "http://forge.example"})
			fe := c.Refuse(t.Context(), "RerunFailedChecks", CapRerunChecks, test.support, Evidence{})
			if fe.Code != codes.CapabilityUnsupported || fe.Capability != CapRerunChecks {
				t.Errorf("Refuse(%v) = code %q capability %q, want %q and %q", test.support, fe.Code, fe.Capability, codes.CapabilityUnsupported, CapRerunChecks)
			}
			if says := strings.Contains(fe.Message.String(), "carries no "+string(CapRerunChecks)); says != test.absent {
				t.Errorf("Refuse(%v) = message %q, says the instance carries none %v, want %v", test.support, fe.Message.String(), says, test.absent)
			}
		})
	}
}

// A refusal's message member reaches the family's class function trimmed of space,
// and the mapper as the class that function names; a message it names no class for,
// a near miss included, reaches the mapper as none.
func TestOnlyAClassedRefusalMessageReachesTheMapperAsItsClass(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
		want string
	}{
		{name: "a_listed_message", body: `{"message":"Resource not accessible"}`, want: "resource"},
		{name: "a_listed_message_with_space", body: `{"message":" Resource not accessible\n"}`, want: "resource"},
		{name: "a_longer_message", body: `{"message":"Resource not accessible, and more"}`, want: ""},
		{name: "another_message", body: `{"message":"Repository was archived so is read-only."}`, want: ""},
		{name: "no_message", body: `{}`, want: ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			var got string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				if _, err := io.WriteString(w, test.body); err != nil {
					t.Errorf("Setup: writing the refusal: %v", err)
				}
			}))
			t.Cleanup(srv.Close)
			opts := testOptions()
			opts.MessageClass = func(message string) string {
				return map[string]string{"Resource not accessible": "resource"}[message]
			}
			opts.Mapper = func(_ string, _ int, _ http.Header, member Member) Verdict {
				got = member.Class
				return Verdict{Kind: codes.KindForbidden}
			}
			c := openConnWith(t, Config{WebBaseURL: srv.URL}, opts, withRetries(0))
			if _, err := c.Do(t.Context(), &Request{Op: "CreatePR", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"}); err == nil {
				t.Fatalf("a read refused with %s answered no error", test.body)
			}
			if got != test.want {
				t.Errorf("a refusal with %s reached the mapper as class %q, want %q", test.body, got, test.want)
			}
		})
	}
}

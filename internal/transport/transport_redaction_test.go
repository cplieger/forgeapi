package transport

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/go/core/masked"
)

// heldCredential is a credential source holding one given token.
type heldCredential string

func (c heldCredential) Token(context.Context) (string, error) { return string(c), nil }
func (heldCredential) Kind() credKind                          { return credKindStatic }
func (heldCredential) State() credState                        { return credValid }

// TestAnAnswersQuotedTextCarriesNoSecretTheRequestHeld holds the text a family
// quotes from an answer free of the credential and of each connection header
// value, whichever member echoes them and however the sanitizer rewrites the text
// around them, and the refusal of the same body free of the instance's words.
//
// The control-byte row's token is whole only once the sanitizer turns the control
// into its space; the tab row's token is whole only as sent, since the sanitizer
// rewrites its tab, and its tail is what would survive.
func TestAnAnswersQuotedTextCarriesNoSecretTheRequestHeld(t *testing.T) {
	const gateway = "gateway-secret-0123"
	for _, test := range []struct {
		name   string
		token  string
		body   string
		absent string
		kept   string
	}{
		{
			name: "message_member_echoing_the_header", token: "held-token-0123",
			body:   `{"message":"cannot use credential Bearer held-token-0123"}`,
			absent: "held-token-0123", kept: "cannot use credential",
		},
		{
			name: "description_echoing_the_token", token: "held-token-0123",
			body:   `{"error":"invalid_token","error_description":"token held-token-0123 is revoked"}`,
			absent: "held-token-0123", kept: "is revoked",
		},
		{
			name: "message_object_carrying_the_token_as_JSON_escapes_it", token: `held"<token>-0123`,
			body:   `{"message":{"credential":["held\"\u003ctoken\u003e-0123 refused"]}}`,
			absent: "token", kept: "refused",
		},
		{
			name: "control_byte_the_sanitizer_turns_into_the_tokens_space", token: "held token-0123",
			body:   `{"message":"refused held\u001btoken-0123 here"}`,
			absent: "held token-0123", kept: "refused",
		},
		{
			name: "tab_inside_the_token_the_sanitizer_rewrites", token: "held\ttoken-0123",
			body:   `{"message":"refused held\ttoken-0123 here"}`,
			absent: "token-0123", kept: "refused",
		},
		{
			name: "connection_header_value", token: "held-token-0123",
			body:   `{"message":"gateway refused key ` + gateway + `"}`,
			absent: gateway, kept: "gateway refused key",
		},
		{
			name: "secret_past_the_bound", token: "held-token-0123",
			body:   `{"message":"` + strings.Repeat("x", 500) + ` held-token-0123"}`,
			absent: "held-t", kept: "xxx",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			said := echoedText(t, test.token, gateway, test.body).String()
			if strings.Contains(said, test.absent) {
				t.Errorf("the quoted text = %q, want no %q: the instance's text echoed a secret the request carried", said, test.absent)
			}
			if !strings.Contains(said, test.kept) {
				t.Errorf("the quoted text = %q, want it to keep %q: the instance's own words are quoted", said, test.kept)
			}
			if fe := echoedRefusal(t, test.token, gateway, test.body); fe.Message.String() != RefusedText(fe.Kind) {
				t.Errorf("Do refused with message %q, want the library's words %q", fe.Message.String(), RefusedText(fe.Kind))
			}
		})
	}
}

// TestQuotedTextRedactsEveryRuneASecretTouches holds an answer's quoted text to one mark over
// every rune an occurrence of a secret covers, in the text as sent or as sanitized,
// so no part of a secret survives beside the mark.
func TestQuotedTextRedactsEveryRuneASecretTouches(t *testing.T) {
	for _, test := range []struct {
		name    string
		token   string
		gateway string
		body    string
		want    string
	}{
		{
			name: "occurrence_the_sanitizer_completes_over_an_earlier_one", token: "a a", gateway: "gateway-secret-0123",
			body: `{"message":"refused a\ra a"}`,
			want: "refused [redacted]",
		},
		{
			name: "header_values_JSON_form_overlapping_the_token", token: "key-0123", gateway: `gw"key`,
			body: `{"message":{"credential":["refused gw\"key-0123"]}}`,
			want: `{"credential":["refused [redacted]"]}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if said := echoedText(t, test.token, test.gateway, test.body).String(); said != test.want {
				t.Errorf("the quoted text = %q, want %q", said, test.want)
			}
		})
	}
}

// TestQuotedTextCarriesNoSecretAsTheInstanceReceivedIt holds an answer's quoted text free of a
// secret echoed as it arrived, its edge whitespace trimmed off the field, and of a
// secret an object message spells with any of JSON's escapes.
func TestQuotedTextCarriesNoSecretAsTheInstanceReceivedIt(t *testing.T) {
	for _, test := range []struct {
		name    string
		token   string
		gateway string
		answer  func(*http.Request) string
		absent  []string
	}{
		{
			name: "header_value_echoed_without_its_edge_whitespace", token: "held-token-0123", gateway: " \tgateway-secret-0123\t ",
			answer: func(r *http.Request) string { return `{"message":"key ` + r.Header.Get("X-Gateway-Key") + ` refused"}` },
			absent: []string{"gateway-secret", "0123"},
		},
		{
			name: "token_echoed_without_its_trailing_whitespace", token: "held-token-0123 \t", gateway: "gateway-secret-0123",
			answer: func(r *http.Request) string { return `{"message":"` + r.Header.Get("Authorization") + ` refused"}` },
			absent: []string{"held-token", "0123"},
		},
		{
			name: "object_message_escaping_the_solidus", token: "held-token-0123", gateway: "gateway/secret",
			answer: func(*http.Request) string { return `{"message":{"key":["gateway\/secret refused"]}}` },
			absent: []string{"gateway", "secret"},
		},
		{
			name: "object_message_with_an_upper_case_unicode_escape", token: "held-token-0123", gateway: "gateway/secret",
			answer: func(*http.Request) string { return `{"message":{"key":["gateway\u002Fsecret refused"]}}` },
			absent: []string{"gateway", "secret"},
		},
		{
			name: "object_message_with_a_surrogate_pair", token: "held-token-0123", gateway: "gateway\U0001F600secret",
			answer: func(*http.Request) string { return `{"message":{"key":["gateway\uD83D\uDE00secret refused"]}}` },
			absent: []string{"gateway", "secret"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			said := answerTo(t, test.token, test.gateway, http.StatusOK, test.answer).text
			for _, absent := range test.absent {
				if strings.Contains(said.String(), absent) {
					t.Errorf("the quoted text = %q, want no %q: the instance's text echoed a secret the request carried", said, absent)
				}
			}
			if !strings.Contains(said.String(), "refused") {
				t.Errorf("the quoted text = %q, want it to keep %q: the instance's own words are quoted", said, "refused")
			}
		})
	}
}

// TestQuotedTextCarriesNoSecretAsAnHTMLEscapingEncoderSpellsIt holds an answer's
// decoded words, quoted, to one mark over a secret in JSON-escaped text they quote
// as an encoder with HTML escaping on (Go's default, Rails') spells it: as given,
// trimmed of its edge whitespace, or untrimmed with that whitespace escaped, and
// over one holding U+2028, which Go's encoder escapes either way.
func TestQuotedTextCarriesNoSecretAsAnHTMLEscapingEncoderSpellsIt(t *testing.T) {
	for _, test := range []struct {
		name    string
		gateway string
		body    string
		want    string
	}{
		{
			name: "as_given", gateway: "<held&token>-0123",
			body: `{"message":"upstream said {\"error\":\"refused \\u003cheld\\u0026token\\u003e-0123\"}"}`,
			want: `upstream said {"error":"refused [redacted]"}`,
		},
		{
			name: "trimmed", gateway: " \t<held&token>-0123\t ",
			body: `{"message":"upstream said {\"error\":\"refused \\u003cheld\\u0026token\\u003e-0123\"}"}`,
			want: `upstream said {"error":"refused [redacted]"}`,
		},
		{
			name: "untrimmed", gateway: " \t<held&token>-0123\t ",
			body: `{"message":"refused  \\t\\u003cheld\\u0026token\\u003e-0123\\t  here"}`,
			want: "refused [redacted] here",
		},
		{
			name: "line_separator", gateway: "held\u2028token-0123",
			body: `{"message":"upstream said {\"error\":\"refused held\\u2028token-0123\"}"}`,
			want: `upstream said {"error":"refused [redacted]"}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if said := echoedText(t, "tok-0000", test.gateway, test.body).String(); said != test.want {
				t.Errorf("the quoted text = %q, want %q", said, test.want)
			}
		})
	}
}

// echoedRefusal is the error a connection holding token and sending gateway as its own
// header value answers with when the instance refuses with body.
func echoedRefusal(t *testing.T, token, gateway, body string) *Failure {
	t.Helper()
	fe := answerTo(t, token, gateway, http.StatusBadRequest, func(*http.Request) string { return body }).failure
	if fe == nil {
		t.Fatal("Do against a 400 = nil, want a *forgeapi.Error")
	}
	return fe
}

// echoedText is what a mapper reads body as saying ([Member.Says]), an answer at 200 to a connection
// holding token and sending gateway as its own header value, quoted as a family
// quotes an answer's text ([Conn.Fail]).
func echoedText(t *testing.T, token, gateway, body string) Quoted {
	t.Helper()
	return answerTo(t, token, gateway, http.StatusOK, func(*http.Request) string { return body }).text
}

// answerRead is what [answerTo] read: the failure of a refusal, or the quoted
// text of an answer.
type answerRead struct {
	failure *Failure
	text    Quoted
}

// answerTo is one request to an instance answering status with a body built from
// the request it received.
func answerTo(t *testing.T, token, gateway string, status int, answer func(*http.Request) string) answerRead {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if _, err := io.WriteString(w, answer(r)); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	c := openTestConn(t, Config{
		WebBaseURL: srv.URL,
		Headers:    []Header{{Name: "X-Gateway-Key", Value: masked.NewSecret(gateway)}},
	}, withCredentialSource(heldCredential(token)))

	resp, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
	var fe *Failure
	if asError(err, &fe) {
		return answerRead{failure: fe}
	}
	if err != nil {
		t.Fatalf("Do = %v, want an answer or a *forgeapi.Error", err)
	}
	r := readRefusal(&Row{}, resp.Body)
	said := r.member(func(string) string { return "" }).Says
	return answerRead{text: c.Fail(t.Context(), "Whoami", REST(http.MethodGet), resp, "", codes.KindUpstream, said).Message}
}

// proxyPassword is the password the proxy tests below hand a connection, and
// proxyBasic its RFC 7617 section 2 Basic credentials beside the user-id
// "forge-client".
const proxyPassword = "proxy-secret-0123"

var proxyBasic = base64.StdEncoding.EncodeToString([]byte("forge-client:" + proxyPassword))

// TestAForgesAnswerCarriesNoneOfTheProxyCredentials holds a refusal free of the
// proxy password and of its Basic credentials where the forge inside the
// tunnel quotes them.
func TestAForgesAnswerCarriesNoneOfTheProxyCredentials(t *testing.T) {
	forge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		body := `{"message":"refused ` + proxyPassword + ` sent as Basic ` + proxyBasic + `"}`
		if _, err := io.WriteString(w, body); err != nil {
			t.Errorf("Setup: writing the forge's refusal: %v", err)
		}
	}))
	t.Cleanup(forge.Close)
	proxy := startProxy(t, proxySpec{scheme: schemeHTTP, forge: forge.Listener.Addr().String()})
	var buf bytes.Buffer
	c := openProxiedConn(t, "http://forge.example.com", proxy.url(), &buf)

	_, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
	var fe *Failure
	if !asError(err, &fe) {
		t.Fatalf("Do against a forge's 400 = %v, want a *forgeapi.Error", err)
	}
	assertNoProxyCredential(t, fe, &buf, "refused")
}

// TestAProxysConnectRefusalCarriesNoneOfTheProxyCredentials holds the transport
// error of a refused CONNECT free of the proxy password and its Basic
// credentials, on the error and on every line logged for the request, which is
// sent once with a retry allowed: the proxy's reason phrase reaches the caller
// as the refusal's class alone.
func TestAProxysConnectRefusalCarriesNoneOfTheProxyCredentials(t *testing.T) {
	proxy := rawListener(t, func(req *http.Request) string {
		return "HTTP/1.1 403 refused " + proxyPassword + " sent as " + req.Header.Get("Proxy-Authorization") + "\r\nContent-Length: 0\r\n\r\n"
	})
	var buf bytes.Buffer
	c := openProxiedConn(t, "https://forge.example.com", "http://"+proxy, &buf, withRetries(1))

	_, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
	var fe *Failure
	if !asError(err, &fe) {
		t.Fatalf("Do through a proxy refusing CONNECT = %v, want a *forgeapi.Error", err)
	}
	if strings.Contains(buf.String(), `"retried_on"`) {
		t.Errorf("the log = %s, want no retry of a proxy's refusal", buf.String())
	}
	assertNoProxyCredential(t, fe, &buf, "the proxy refused the tunnel")
}

// TestALostAnswerCarriesNoSecretTheRequestHeld holds the failure of an answer
// whose body could not be read free of every secret the request carried: net/http
// quotes a malformed chunked trailer line in its error, and an instance may echo
// the proxy password, its Basic credentials, the credential or a connection
// header value there; the caller reads the error's class alone.
func TestALostAnswerCarriesNoSecretTheRequestHeld(t *testing.T) {
	const token, gateway = "token-secret-0123", "gateway-secret-0123"
	forge := rawListener(t, func(req *http.Request) string {
		return "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nTransfer-Encoding: chunked\r\n\r\n" +
			"2\r\n{}\r\n0\r\nrefused " + proxyPassword + " " + proxyBasic + " " +
			req.Header.Get("Authorization") + " " + req.Header.Get("X-Gateway-Key") + "\r\n\r\n"
	})
	proxy := startProxy(t, proxySpec{scheme: schemeHTTP, forge: forge})
	var buf bytes.Buffer
	conn := Config{
		WebBaseURL: "http://forge.example.com", Proxy: proxy.url(),
		ProxyUsername: "forge-client", ProxyPassword: masked.NewSecret(proxyPassword),
		Headers: []Header{{Name: "X-Gateway-Key", Value: masked.NewSecret(gateway)}},
	}
	c, err := Open(&conn, settingsFor(
		withCredentialSource(heldCredential(token)),
		withPlaintextHTTP(true),
		withRetries(0),
		withLogger(recordingLogger(&buf)),
	), resolvedBy(testDNS()))
	if err != nil {
		t.Fatalf("Setup: Open over proxy %q: %v", proxy.url(), err)
	}
	t.Cleanup(c.Close)

	_, err = c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
	var fe *Failure
	if !asError(err, &fe) {
		t.Fatalf("Do against an answer with a malformed trailer = %v, want a *forgeapi.Error", err)
	}
	assertNoProxyCredential(t, fe, &buf, "lost the answer from the forge: malformed response header")
	assertAbsent(t, fe, &buf, token, gateway)
}

// TestAMalformedHeadCarriesNoSecretTheRequestHeld holds the transport error of an
// answer whose head net/http cannot parse free of the credential and the
// connection's header values, on the error and on every line logged for the
// request, its retry included: net/http quotes the offending header line or
// status code in its error, which reaches the caller as its class alone.
func TestAMalformedHeadCarriesNoSecretTheRequestHeld(t *testing.T) {
	const token, gateway = "token-secret-0123", "gateway-secret-0123"
	for _, test := range []struct {
		head   func(*http.Request) string
		name   string
		kept   string
		absent []string
	}{
		{
			name: "header_line_without_a_colon",
			head: func(req *http.Request) string {
				return "HTTP/1.1 200 OK\r\nrefused " + req.Header.Get("Authorization") + " " + req.Header.Get("X-Gateway-Key") + "\r\n\r\n"
			},
			kept: "malformed response header", absent: []string{token, gateway},
		},
		{
			name: "status_code_not_three_digits",
			head: func(*http.Request) string { return "HTTP/1.1 " + token + "\r\n\r\n" },
			kept: "transport failure", absent: []string{token},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			web := rawListener(t, test.head)
			var buf bytes.Buffer
			c, err := Open(&Config{
				WebBaseURL: "http://" + web,
				Headers:    []Header{{Name: "X-Gateway-Key", Value: masked.NewSecret(gateway)}},
			}, settingsFor(
				withCredentialSource(heldCredential(token)),
				withPlaintextHTTP(true),
				withPrivateAddresses(true),
				withRetries(1),
				withLogger(recordingLogger(&buf)),
			), testOptions())
			if err != nil {
				t.Fatalf("Setup: Open(%q): %v", web, err)
			}
			t.Cleanup(c.Close)

			_, err = c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
			var fe *Failure
			if !asError(err, &fe) {
				t.Fatalf("Do against a malformed head = %v, want a *forgeapi.Error", err)
			}
			if retried := `"retried_on":"` + test.kept + `"`; !strings.Contains(buf.String(), retried) {
				t.Fatalf("the log = %s, want a line with %s", buf.String(), retried)
			}
			if !strings.Contains(fe.Message.String(), test.kept) {
				t.Errorf("Do failed with message %q, want it to keep %q", fe.Message.String(), test.kept)
			}
			assertAbsent(t, fe, &buf, test.absent...)
		})
	}
}

// rawListener answers every request on a fresh loopback address with the raw
// HTTP/1.1 response answer builds from it, then closes the connection, and
// returns the address.
func rawListener(t *testing.T, answer func(*http.Request) string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Setup: listening: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			if req, err := http.ReadRequest(bufio.NewReader(conn)); err == nil {
				_, _ = io.WriteString(conn, answer(req))
			}
			_ = conn.Close()
		}
	}()
	return ln.Addr().String()
}

// assertAbsent fails when fe or the log in buf carries any of secrets.
func assertAbsent(t *testing.T, fe *Failure, buf *bytes.Buffer, secrets ...string) {
	t.Helper()
	for _, secret := range secrets {
		if strings.Contains(fe.Error(), secret) {
			t.Errorf("the failure = %q, want no %q: the answer echoed a secret the request carried", fe.Error(), secret)
		}
		if strings.Contains(buf.String(), secret) {
			t.Errorf("the log = %s, want no %q", buf.String(), secret)
		}
	}
}

// openProxiedConn opens a connection to web over proxy with the user-id
// "forge-client" and proxyPassword, logging to buf.
func openProxiedConn(t *testing.T, web, proxy string, buf *bytes.Buffer, extra ...option) *Conn {
	t.Helper()
	conn := Config{
		WebBaseURL: web, Proxy: proxy,
		ProxyUsername: "forge-client", ProxyPassword: masked.NewSecret(proxyPassword),
	}
	c, err := Open(&conn, settingsFor(append([]option{
		withCredentialSource(stubCredential{}),
		withPlaintextHTTP(true),
		withPrivateAddresses(true),
		withLogger(recordingLogger(buf)),
	}, extra...)...), resolvedBy(testDNS()))
	if err != nil {
		t.Fatalf("Setup: Open over proxy %q: %v", proxy, err)
	}
	t.Cleanup(c.Close)
	return c
}

// assertNoProxyCredential fails when fe or the log in buf carries the proxy
// password or its Basic credentials, or when fe's message is not said.
func assertNoProxyCredential(t *testing.T, fe *Failure, buf *bytes.Buffer, said string) {
	t.Helper()
	for _, absent := range []string{proxyPassword, proxyBasic} {
		if strings.Contains(fe.Error(), absent) {
			t.Errorf("Do failed with %q, want no %q: the proxy's text echoed a credential the request carried", fe.Error(), absent)
		}
		if strings.Contains(buf.String(), absent) {
			t.Errorf("the log = %s, want no %q", buf.String(), absent)
		}
	}
	if !strings.Contains(fe.Message.String(), said) {
		t.Errorf("Do failed with message %q, want it to say %q", fe.Message.String(), said)
	}
}

// failingCredential is a credential source whose failure says the text given, as a
// consumer's source may when it quotes what its own store answered.
type failingCredential string

func (c failingCredential) Token(context.Context) (string, error) { return "", errors.New(string(c)) }

func (failingCredential) Kind() credKind   { return credKindStatic }
func (failingCredential) State() credState { return credValid }

// TestACredentialSourcesFailureCarriesNoConnectionSecret holds the error a failing
// credential source becomes to the library's fixed text, so a connection header
// value the source's own words quote never reaches it.
func TestACredentialSourcesFailureCarriesNoConnectionSecret(t *testing.T) {
	const gateway = "gateway-secret-0123"
	c := openTestConn(t, Config{WebBaseURL: "http://forge.example", Headers: gatewayHeader(gateway)},
		withCredentialSource(failingCredential("store refused key "+gateway)))
	_, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
	var fe *Failure
	if !asError(err, &fe) {
		t.Fatalf("a read whose credential source failed = %v, want a *forgeapi.Error", err)
	}
	if strings.Contains(fe.Message.String(), gateway) || strings.Contains(fe.Error(), gateway) {
		t.Errorf("the failure = %q, want the connection header value absent", fe.Message.String())
	}
	if fe.Message.String() != textSourceFailed || fe.Code != codes.SourceFailed {
		t.Errorf("the failure = code %q message %q, want %q with the fixed text %q", fe.Code, fe.Message.String(), codes.SourceFailed, textSourceFailed)
	}
}

// spentCredential is a credential source that answers token once and fails naming
// it after that, as a consumer's source may when its store revoked a token it
// issued. It asks for a resend after every 401.
type spentCredential struct {
	token string
	asked atomic.Int32
}

func (s *spentCredential) Token(context.Context) (string, error) {
	if s.asked.Add(1) == 1 {
		return s.token, nil
	}
	return "", errors.New("the store revoked " + s.token)
}

func (*spentCredential) Kind() credKind      { return credKindStatic }
func (*spentCredential) State() credState    { return credValid }
func (*spentCredential) Discard(string) bool { return true }

// TestACredentialSourcesFailureCarriesNoTokenItAnsweredBefore holds the error a
// credential source becomes free of a token the source answered earlier, on an
// earlier read or on the attempt a 401 sent back, where its failure quotes it.
func TestACredentialSourcesFailureCarriesNoTokenItAnsweredBefore(t *testing.T) {
	const token = "spent-token-0123"
	for _, test := range []struct {
		name     string
		statuses []int
		reads    int
	}{
		{name: "on_a_later_read", statuses: []int{http.StatusOK}, reads: 2},
		{name: "on_the_resend_a_401_asked_for", statuses: []int{http.StatusUnauthorized, http.StatusOK}, reads: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				dc := openDiscardCase(t, &spentCredential{token: token}, newScriptedWire(test.statuses...))
				var err error
				for range test.reads {
					_, err = dc.conn.Do(t.Context(), whoami())
				}
				assertSourceFailureOmits(t, err, dc.buf, token)
			})
		})
	}
}

// pairedCredential is a credential source that answers its token beside an error
// naming it, a pair Go's convention makes no answer.
type pairedCredential string

func (c pairedCredential) Token(context.Context) (string, error) {
	return string(c), errors.New("the store revoked " + string(c))
}

func (pairedCredential) Kind() credKind   { return credKindStatic }
func (pairedCredential) State() credState { return credValid }

// TestACredentialSourcesFailureCarriesNoTokenItAnsweredBesideIt holds the error a
// credential source becomes free of the token it answered beside that error,
// though no request carried it.
func TestACredentialSourcesFailureCarriesNoTokenItAnsweredBesideIt(t *testing.T) {
	const token = "paired-token-0123"
	synctest.Test(t, func(t *testing.T) {
		dc := openDiscardCase(t, pairedCredential(token), newScriptedWire(http.StatusOK))
		_, err := dc.conn.Do(t.Context(), whoami())
		assertSourceFailureOmits(t, err, dc.buf, token)
	})
}

// rotatingCredential is a credential source that answers each of tokens in turn
// and, after the last, fails naming revoked.
type rotatingCredential struct {
	revoked string
	tokens  []string
	asked   atomic.Int32
}

func (s *rotatingCredential) Token(context.Context) (string, error) {
	if i := int(s.asked.Add(1)) - 1; i < len(s.tokens) {
		return s.tokens[i], nil
	}
	return "", errors.New("the store revoked " + s.revoked)
}

func (*rotatingCredential) Kind() credKind   { return credKindStatic }
func (*rotatingCredential) State() credState { return credValid }

// TestATokenCarriedAgainOutlastsTheTokensCarriedBeforeIt holds a token the
// connection's requests carried again as recently carried: after eight distinct
// tokens, the first again and a ninth, a source's failure naming the first still
// has it redacted.
func TestATokenCarriedAgainOutlastsTheTokensCarriedBeforeIt(t *testing.T) {
	const reused = "reused-token-0123"
	tokens := []string{reused}
	for i := 1; i < 8; i++ {
		tokens = append(tokens, fmt.Sprintf("other-token-%d", i))
	}
	tokens = append(tokens, reused, "ninth-token")
	synctest.Test(t, func(t *testing.T) {
		dc := openDiscardCase(t, &rotatingCredential{tokens: tokens, revoked: reused}, newScriptedWire(http.StatusOK))
		var err error
		for range len(tokens) + 1 {
			_, err = dc.conn.Do(t.Context(), whoami())
		}
		assertSourceFailureOmits(t, err, dc.buf, reused)
	})
}

// textSourceFailed is the fixed text a source's plain error is answered with.
const textSourceFailed = "the credential source failed"

// assertSourceFailureOmits holds err, a read's credential source failure, to
// [codes.SourceFailed] with the fixed text, transient and retryable, whose
// Message, Error() and every logged error omit token, and whose line carries
// its diagnostic id.
func assertSourceFailureOmits(t *testing.T, err error, buf *bytes.Buffer, token string) *Failure {
	t.Helper()
	var fe *Failure
	if !asError(err, &fe) {
		t.Fatalf("a read whose credential source failed = %v, want a *forgeapi.Error", err)
	}
	for _, said := range []string{fe.Message.String(), fe.Error()} {
		if strings.Contains(said, token) {
			t.Errorf("the failure = %q, want the token the source answered redacted", said)
		}
	}
	if fe.Message.String() != textSourceFailed || fe.Code != codes.SourceFailed || fe.Kind != codes.KindTransient || !fe.Retryable {
		t.Errorf("the failure = code %q kind %v retryable %t message %q, want %q, transient, retryable, %q",
			fe.Code, fe.Kind, fe.Retryable, fe.Message.String(), codes.SourceFailed, textSourceFailed)
	}
	carried := 0
	for _, line := range records(t, buf) {
		said, ok := line["error"].(string)
		if !ok {
			continue
		}
		carried++
		if strings.Contains(said, token) {
			t.Errorf("the line's error = %q, want the token absent", said)
		}
		if line["diag_id"] != fe.DiagID {
			t.Errorf("the line's diag_id = %v, want the failure's %q", line["diag_id"], fe.DiagID)
		}
	}
	if carried == 0 {
		t.Error("no line carries the failure, want the read's line to")
	}
	return fe
}

// lapsedCredential is a credential source that answers token once and, after
// that, fails with its own deadline's error while the caller's context is live,
// wrapped in words naming the token where named is set.
type lapsedCredential struct {
	token string
	named bool
	asked atomic.Int32
}

func (s *lapsedCredential) Token(context.Context) (string, error) {
	if s.asked.Add(1) == 1 {
		return s.token, nil
	}
	if s.named {
		return "", fmt.Errorf("refreshing %s: %w", s.token, context.DeadlineExceeded)
	}
	return "", context.DeadlineExceeded
}

func (*lapsedCredential) Kind() credKind   { return credKindStatic }
func (*lapsedCredential) State() credState { return credValid }

// TestACredentialSourcesOwnTimeoutIsTheSourcesFailure holds a source's deadline
// error on a live call as the source's failure: nothing was sent, so it is not an
// unreachable instance, and its fixed text carries none of the source's words.
func TestACredentialSourcesOwnTimeoutIsTheSourcesFailure(t *testing.T) {
	const token = "lapsed-token-0123"
	for _, test := range []struct {
		name  string
		named bool
	}{
		{name: "wrapped_in_words_naming_a_token", named: true},
		{name: "as_the_bare_sentinel"},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				dc := openDiscardCase(t, &lapsedCredential{token: token, named: test.named}, newScriptedWire(http.StatusOK))
				var err error
				for range 2 {
					_, err = dc.conn.Do(t.Context(), whoami())
				}
				fe := assertSourceFailureOmits(t, err, dc.buf, token)
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("errors.Is(the failure, context.DeadlineExceeded) = false, want the source's sentinel reachable")
				}
				if fe.Code == codes.Unreachable {
					t.Errorf("the failure = code %q, want the source's failure, not an unreachable instance", fe.Code)
				}
			})
		})
	}
}

// sharingCredential is a credential source whose every failure is the one
// refusal it holds, as the root's adapter answers a source's sentinel.
type sharingCredential struct{ refusal *SourceRefusal }

func (c sharingCredential) Token(context.Context) (string, error) { return "", c.refusal }
func (sharingCredential) Kind() credKind                          { return credKindStatic }
func (sharingCredential) State() credState                        { return credValid }

// TestACredentialSourcesRefusalIsAnsweredAsACopy holds a source's refusal, as the
// root's adapter hands it over, unwritten across the reads it fails: each read
// answers a copy carrying its own operation and diagnostic id, and errors.Is
// still reaches what the refusal keeps. The adapter's own rules for a consumer's
// error are the root's tests (source_internal_test.go).
func TestACredentialSourcesRefusalIsAnsweredAsACopy(t *testing.T) {
	kept := errors.New("the store holds no token")
	sentinel := &SourceRefusal{Refusal: kept, Failure: Failure{
		Code: codes.ReconnectRequired, Kind: codes.KindUnauthorized, Message: quotedForTest("the credential source refused"),
	}}
	want := *sentinel
	c := openTestConn(t, Config{WebBaseURL: "http://forge.example"},
		withCredentialSource(sharingCredential{refusal: sentinel}))
	var ids []string
	for range 2 {
		_, err := c.Do(t.Context(), whoami())
		var fe *Failure
		if !asError(err, &fe) || fe == &sentinel.Failure {
			t.Fatalf("a read the source refused = %v, want a copy of the source's refusal", err)
		}
		if fe.Op != "Whoami" || fe.Code != want.Failure.Code || fe.Kind != want.Failure.Kind ||
			fe.Message.String() != want.Failure.Message.String() || fe.DiagID == "" || !errors.Is(err, kept) {
			t.Errorf("the answered refusal = %+v, want the source's kind and message with the read's operation and an id", fe)
		}
		ids = append(ids, fe.DiagID)
	}
	if !reflect.DeepEqual(*sentinel, want) {
		t.Errorf("the source's refusal = %+v after two reads, want it as the consumer built it, %+v", *sentinel, want)
	}
	if ids[0] == ids[1] {
		t.Errorf("both reads answered diagnostic id %q, want one each", ids[0])
	}
}

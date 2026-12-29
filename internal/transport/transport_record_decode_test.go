package transport

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/go/core/jsonx"
)

// refusingThenServing answers its first request with a 502 and every later one with
// body, as JSON.
func refusingThenServing(t *testing.T, body string) *httptest.Server {
	t.Helper()
	seen := &atomic.Int64{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if seen.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
		}
		if _, err := io.WriteString(w, body); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestAnAnswerIntoThatDoesNotDecodeIsRecordedOnceWithItsCause(t *testing.T) {
	for _, test := range []struct {
		name  string
		body  string
		cause string
	}{
		{name: "an_empty_200", body: "", cause: "empty response body"},
		{name: "a_truncated_200", body: `{"name":`, cause: "decoding response: "},
	} {
		t.Run(test.name, func(t *testing.T) {
			srv := refusingThenServing(t, test.body)
			var buf bytes.Buffer
			c := openTestConn(t, Config{WebBaseURL: srv.URL}, withRetries(2), withLogger(recordingLogger(&buf)))
			var into struct {
				Name string `json:"name"`
			}
			_, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user", Into: &into})
			var fe *Failure
			if !asError(err, &fe) || fe.Code != codes.Validation || fe.Kind != codes.KindUpstream || fe.Message.String() != "response body did not decode" {
				t.Fatalf("a 200 that does not decode = %v, want the validation failure of kind upstream", err)
			}
			line := onlyRecord(t, &buf)
			if got, _ := line["error"].(string); !strings.HasPrefix(got, test.cause) {
				t.Errorf("the record = error %q, want the decode error, starting %q", got, test.cause)
			}
			if line["content_type"] != "application/json" || line["body_bytes"] != float64(len(test.body)) {
				t.Errorf("the record = content_type %v, body_bytes %v, want application/json, %d",
					line["content_type"], line["body_bytes"], len(test.body))
			}
			if line["level"] != "WARN" || line["status"] != float64(http.StatusOK) || line["diag_id"] != fe.DiagID {
				t.Errorf("the record = level %v, status %v, diag_id %v, want WARN, 200, %s", line["level"], line["status"], line["diag_id"], fe.DiagID)
			}
			if line["attempt"] != float64(2) || line["retried_on"] != "502" {
				t.Errorf("the record = attempt %v, retried_on %v, want 2, 502: the body came from the retried exchange",
					line["attempt"], line["retried_on"])
			}
		})
	}
}

// refusingDecoder fails its decode with the value it was handed, as a custom
// unmarshaler's error can.
type refusingDecoder struct{}

func (*refusingDecoder) UnmarshalJSON(b []byte) error { return errors.New(string(b)) }

func TestADecodeLineCarriesItsClassAndNoInput(t *testing.T) {
	token := ("github_pat_" + strings.Repeat("A1b2c3D4", 12))[:93]
	const path = "/repos/acme/private"
	for _, test := range []struct {
		name string
		body string
		want string
	}{
		{name: "a_time_holding_the_credential", body: `{"at":"` + token + `"}`, want: `^decoding response: a value its type refused at byte [0-9]+$`},
		{name: "a_time_holding_a_path", body: `{"at":"` + path + `"}`, want: `^decoding response: a value its type refused at byte [0-9]+$`},
		{name: "a_custom_decoder_quoting_its_input", body: `{"custom":"` + path + `"}`, want: `^decoding response: a value its type refused at byte [0-9]+$`},
		{name: "a_string_into_a_number", body: `{"n":"` + path + `"}`, want: `^decoding response: a value of the wrong JSON type at byte \d+$`},
		{name: "a_string_that_is_not_unicode", body: "{\"name\":\"" + path + "\xff\"}", want: `^decoding response: a string that is not Unicode text at byte \d+$`},
		{name: "a_cut_document", body: `{"name":"` + path, want: `^decoding response: malformed JSON at byte \d+$`},
		{name: "a_repeated_credential_name", body: `{"` + token + `":1,"` + token + `":2}`, want: `^decoding response: a member name repeated at byte \d+$`},
		{name: "a_second_value", body: `{"name":"x"} "` + path + `"`, want: `^decoding response: data after the value at byte \d+$`},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				wire := roundTripFunc(func(r *http.Request) (*http.Response, error) {
					time.Sleep(time.Second)
					return jsonAnswer(r, http.StatusOK, test.body), nil
				})
				var buf bytes.Buffer
				c := openTestConn(t, Config{WebBaseURL: "http://forge.example"}, withWireTransport(wire),
					withCredentialSource(heldCredential(token)), withLogger(recordingLogger(&buf)))
				var into struct {
					At     time.Time       `json:"at"`
					Custom refusingDecoder `json:"custom"`
					Name   string          `json:"name"`
					N      int             `json:"n"`
				}
				_, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user", Into: &into})
				if err == nil {
					t.Fatal("Do = nil, want the decode failure")
				}
				if strings.Contains(err.Error(), token[:16]) || strings.Contains(err.Error(), path) {
					t.Errorf("Do = %v, want no part of the body", err)
				}
				line := onlyRecord(t, &buf)
				got, _ := line["error"].(string)
				if !regexp.MustCompile(test.want).MatchString(got) {
					t.Errorf("the record = error %q, want it to match %s", got, test.want)
				}
				if ms, _ := line["duration_ms"].(float64); ms <= 0 {
					t.Errorf("the record = duration_ms %v, want the exchange's own time, above 0", line["duration_ms"])
				}
			})
		})
	}
}

func TestADecodeBoundNamesItsBoundAndOffset(t *testing.T) {
	for _, test := range []struct {
		cause error
		name  string
		want  string
	}{
		{name: "the_body_length", cause: &jsonx.Error{Kind: jsonx.TooLong, Limit: 10}, want: "decoding response: body length over 10"},
		{name: "the_element_count", cause: fmt.Errorf("decoding response: %w", &jsonx.Error{Kind: jsonx.TooManyElements, Limit: 5, Offset: 42}), want: "decoding response: element count over 5 at byte 42"},
		{name: "the_nesting_depth", cause: &jsonx.Error{Kind: jsonx.TooDeep, Limit: 3, Offset: 7}, want: "decoding response: nesting depth over 3 at byte 7"},
		{name: "a_kind_of_a_later_jsonx", cause: &jsonx.Error{Kind: "later", Offset: 4}, want: "decoding response: a value its type refused at byte 4"},
		{name: "an_empty_body", cause: errEmptyBody, want: "empty response body"},
		{name: "a_syntax_error", cause: &jsonx.Error{Kind: jsonx.Malformed, Offset: 9}, want: "decoding response: malformed JSON at byte 9"},
		{name: "a_malformed_document_with_no_offset", cause: &jsonx.Error{Kind: jsonx.Malformed, Offset: -1}, want: "decoding response: malformed JSON"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := decodeText(test.cause).String(); got != test.want {
				t.Errorf("decodeText(%v) = %q, want %q", test.cause, got, test.want)
			}
		})
	}
}

func TestADecodeLineCarriesTheOffsetTheDecoderReports(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
		want string
	}{
		{name: "a_string_that_is_not_unicode", body: "{\"name\":\"a\xff\"}", want: "decoding response: a string that is not Unicode text at byte " + strconv.Itoa(len(`{"name":"a`))},
		{name: "a_later_string_that_is_not_unicode", body: "{\"id\":1,\"name\":\"a\xff\"}", want: "decoding response: a string that is not Unicode text at byte " + strconv.Itoa(len(`{"id":1,"name":"a`))},
		{name: "a_trailing_comma", body: `{"name":"x",}`, want: "decoding response: malformed JSON at byte " + strconv.Itoa(len(`{"name":"x"`))},
		{name: "a_repeated_member", body: `{"name":"x","name":"y"}`, want: "decoding response: a member name repeated at byte " + strconv.Itoa(len(`{"name":"x",`))},
		{name: "a_second_value", body: `{"name":"x"} 1`, want: "decoding response: data after the value at byte " + strconv.Itoa(len(`{"name":"x"} `))},
	} {
		t.Run(test.name, func(t *testing.T) {
			var into struct {
				Name string `json:"name"`
				ID   int    `json:"id"`
			}
			err := decode([]byte(test.body), &into)
			if got := decodeText(err).String(); got != test.want {
				t.Errorf("decodeText(decode(%q)) = %q, want %q", test.body, got, test.want)
			}
		})
	}
}

func TestAFailDecodeWithNoCauseNamesTheMissingCause(t *testing.T) {
	var buf bytes.Buffer
	c := openTestConn(t, Config{WebBaseURL: "http://forge.example"}, withLogger(recordingLogger(&buf)))
	resp := &Response{Status: http.StatusOK, Header: http.Header{"Content-Type": {"text/html"}}, Body: []byte("<html>")}
	fe := c.FailDecode(Call(t.Context(), "ListThings"), "ListThings", REST(http.MethodGet), resp, nil)
	if fe.Code != codes.Validation || fe.Kind != codes.KindUpstream || fe.Status != http.StatusOK {
		t.Errorf("FailDecode = code %q, kind %v, status %d, want validation, upstream, 200", fe.Code, fe.Kind, fe.Status)
	}
	line := onlyRecord(t, &buf)
	if line["error"] != "decode error missing" {
		t.Errorf("the record = error %v, want decode error missing", line["error"])
	}
	if line["content_type"] != "text/html" || line["body_bytes"] != float64(len("<html>")) {
		t.Errorf("the record = content_type %v, body_bytes %v, want text/html, 6", line["content_type"], line["body_bytes"])
	}
}

func TestADecodeLineNamesAMediaTypeOutsideASCIIOther(t *testing.T) {
	for _, header := range []string{"appl\u0130cation/json", "text/pla\u0130n; charset=utf-8"} {
		t.Run(header, func(t *testing.T) {
			var buf bytes.Buffer
			c := openTestConn(t, Config{WebBaseURL: "http://forge.example"}, withLogger(recordingLogger(&buf)))
			resp := &Response{Status: http.StatusOK, Header: http.Header{"Content-Type": {header}}, Body: []byte("{}")}
			c.FailDecode(Call(t.Context(), "ListThings"), "ListThings", REST(http.MethodGet), resp, nil)
			if line := onlyRecord(t, &buf); line["content_type"] != tokenOther {
				t.Errorf("the record = content_type %v, want %s: no listed media type is spelled outside ASCII", line["content_type"], tokenOther)
			}
		})
	}
}

func TestABodyFailureCarriesTheCheckThatFailed(t *testing.T) {
	var buf bytes.Buffer
	c := openTestConn(t, Config{WebBaseURL: "http://forge.example"}, withLogger(recordingLogger(&buf)))
	check := errors.New("rows are null")
	fe := c.FailBody(Call(t.Context(), "ListThings"), "ListThings", REST(http.MethodGet), &Response{Status: http.StatusOK}, check)
	if fe.Message.String() != "response body did not decode" {
		t.Errorf("FailBody = message %q, want response body did not decode", fe.Message.String())
	}
	line := onlyRecord(t, &buf)
	if line["error"] != check.Error() {
		t.Errorf("the record = error %v, want the check %q", line["error"], check.Error())
	}
	for _, key := range []string{"content_type", "body_bytes"} {
		if got, ok := line[key]; ok {
			t.Errorf("the record = %s %v, want the attribute absent: the body decoded", key, got)
		}
	}
}

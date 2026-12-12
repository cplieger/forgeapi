package creds_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/masked"
)

func slowDown(interval string) reply {
	body := `{"error":"slow_down"}`
	if interval != "" {
		body = `{"error":"slow_down","interval":` + interval + `}`
	}
	return reply{status: http.StatusBadRequest, body: body}
}

// gaps is the time between each poll that left and the one before it.
func gaps(sent []grantSent) []time.Duration {
	var out []time.Duration
	for i := 1; i < len(sent); i++ {
		out = append(out, sent[i].at.Sub(sent[i-1].at))
	}
	return out
}

func TestTheCadence(t *testing.T) {
	t.Run("a_slow_down_widens_by_five_seconds_or_to_the_stated_interval", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			g := startGrant(t, newGrantWire(githubCodes(5, 900), slowDown("2"), slowDown("30")))
			if _, _, err := g.Poll(t.Context()); err != nil || g.Interval() != 10*time.Second {
				t.Errorf("after slow_down stating 2 from 5 s: Poll = %v, Interval %v, want nil and 10s", err, g.Interval())
			}
			if _, _, err := g.Poll(t.Context()); err != nil || g.Interval() != 30*time.Second {
				t.Errorf("after slow_down stating 30 from 10 s: Poll = %v, Interval %v, want nil and 30s", err, g.Interval())
			}
		})
	})
	for _, test := range []struct {
		rep  reply
		name string
		want time.Duration
	}{
		{name: "a_reset_after_the_write_doubles_it", rep: reset, want: 10 * time.Second},
		{name: "a_dial_timeout_doubles_it", rep: timedOutDial, want: 10 * time.Second},
		{name: "a_refused_dial_leaves_it", rep: refusedDial, want: 5 * time.Second},
		{name: "a_server_failure_doubles_it", rep: reply{status: http.StatusServiceUnavailable, body: "<html>down</html>"}, want: 10 * time.Second},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newGrantWire(githubCodes(5, 900), test.rep, pending())
				g := startGrant(t, w)
				_, _, err := g.Poll(t.Context())
				if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || !fe.Retryable || fe.Kind != forgeapi.KindTransient {
					t.Errorf("Poll = %v, want a retryable transient failure", err)
				}
				if g.Interval() != test.want {
					t.Errorf("Interval = %v, want %v", g.Interval(), test.want)
				}
				if _, _, err := g.Poll(t.Context()); err != nil {
					t.Errorf("the next Poll = %v, want nil: the grant stays open", err)
				}
			})
		})
	}
	t.Run("a_stated_wait_holds_the_next_poll", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newGrantWire(githubCodes(5, 900), reply{status: http.StatusTooManyRequests, body: `{"message":"slow"}`, header: []string{"Retry-After", "40"}}, pending())
			g := startGrant(t, w)
			_, _, err := g.Poll(t.Context())
			if fe := grantErr(t, err, "", http.StatusTooManyRequests); fe.Kind != forgeapi.KindRateLimited || fe.RetryAfter != 40*time.Second {
				t.Errorf("a 429 = kind %v, RetryAfter %v, want rate limited with 40s", fe.Kind, fe.RetryAfter)
			}
			if _, _, err := g.Poll(t.Context()); err != nil {
				t.Fatalf("the next Poll = %v, want nil", err)
			}
			if got := gaps(w.polled()); !slices.Equal(got, []time.Duration{40 * time.Second}) || g.Interval() != 5*time.Second {
				t.Errorf("polls %v apart with Interval %v, want 40s apart and 5s unchanged", got, g.Interval())
			}
		})
	})
	t.Run("a_throttled_slow_down_keeps_polling_after_the_wait", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newGrantWire(githubCodes(5, 900), reply{status: http.StatusTooManyRequests, body: `{"error":"slow_down"}`, header: []string{"Retry-After", "40"}}, pending())
			g := startGrant(t, w)
			for range 2 {
				if _, _, err := g.Poll(t.Context()); err != nil {
					t.Fatalf("Poll = %v, want nil", err)
				}
			}
			if got := gaps(w.polled()); !slices.Equal(got, []time.Duration{40 * time.Second}) || g.Interval() != 10*time.Second {
				t.Errorf("polls %v apart with Interval %v, want 40s and 10s", got, g.Interval())
			}
		})
	})
	t.Run("an_issuers_interval_is_never_lowered", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newGrantWire(githubCodes(600, 3600), pending(), slowDown(""), pending())
			g := startGrant(t, w)
			started := time.Now()
			for range 3 {
				if _, _, err := g.Poll(t.Context()); err != nil {
					t.Fatalf("Poll = %v, want nil", err)
				}
			}
			sent := w.polled()
			if first := sent[0].at.Sub(started); first != 600*time.Second {
				t.Errorf("the first poll left %v after the start, want 600s", first)
			}
			if got := gaps(sent); !slices.Equal(got, []time.Duration{600 * time.Second, 605 * time.Second}) {
				t.Errorf("polls %v apart, want 600s then 605s after slow_down", got)
			}
		})
	})
	for _, interval := range []int64{1_000_000_000, math.MaxInt64} {
		t.Run("an_interval_of_"+strconv.FormatInt(interval, 10)+"_seconds_sends_nothing", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newGrantWire(githubCodes(interval, 900), pending())
				g := startGrant(t, w)
				started := time.Now()
				_, _, err := g.Poll(t.Context())
				grantErr(t, err, forgeapi.CodeGrantExpired, 0)
				if waited := time.Since(started); waited != 900*time.Second || len(w.polled()) != 0 {
					t.Errorf("interval %d s: Poll returned after %v with %d poll(s), want 900s and none", interval, waited, len(w.polled()))
				}
			})
		})
	}
	t.Run("timeouts_widen_it_until_no_poll_fits_before_the_expiry", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newGrantWire(githubCodes(5, 900), reset)
			g := startGrant(t, w)
			started := time.Now()
			want := 5 * time.Second
			for {
				_, _, err := g.Poll(t.Context())
				if codeOf(err) == forgeapi.CodeGrantExpired {
					break
				}
				if want *= 2; g.Interval() != want {
					t.Fatalf("Interval after a timeout = %v, want %v", g.Interval(), want)
				}
			}
			if n, waited := len(w.polled()), time.Since(started); n != 7 || waited != 900*time.Second {
				t.Errorf("%d polls left and the last Poll returned at %v, want 7 (at 5, 15, 35, 75, 155, 315, 635 s) and 900s", n, waited)
			}
		})
	})
	t.Run("a_hundred_slow_downs_add_five_seconds_each", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			g := startGrant(t, newGrantWire(githubCodes(5, 86400), slowDown("")))
			for range 100 {
				if _, _, err := g.Poll(t.Context()); err != nil {
					t.Fatalf("Poll = %v, want nil", err)
				}
			}
			if g.Interval() != 505*time.Second {
				t.Errorf("Interval after 100 slow_down = %v, want 505s", g.Interval())
			}
		})
	})
}

// TestATerminalMemberEndsTheGrant: an error member other than
// authorization_pending and slow_down ends the grant after one request, at
// any status, and the next Poll answers that end again, sending nothing (RFC
// 8628 section 3.5).
func TestATerminalMemberEndsTheGrant(t *testing.T) {
	for _, test := range []struct {
		name, body, text string
		status           int
	}{
		{name: "invalid_client", status: 400, body: `{"error":"invalid_client"}`, text: "the issuer answered invalid_client"},
		{name: "invalid_grant", status: 400, body: `{"error":"invalid_grant"}`, text: "the issuer answered invalid_grant"},
		{name: "unauthorized_client", status: 400, body: `{"error":"unauthorized_client"}`, text: "the issuer answered unauthorized_client"},
		{name: "server_error_at_400", status: 400, body: `{"error":"server_error"}`, text: "the issuer answered server_error"},
		{name: "server_error_inside_a_503", status: 503, body: `{"error":"server_error"}`, text: "the issuer answered server_error"},
		{name: "temporarily_unavailable", status: 400, body: `{"error":"temporarily_unavailable"}`, text: "the issuer answered temporarily_unavailable"},
		{name: "an_undocumented_member", status: 400, body: `{"error":"device-1-leaked"}`, text: "the issuer answered an error member no OAuth document defines"},
		{name: "incorrect_device_code", status: 200, body: `{"error":"incorrect_device_code"}`, text: "the issuer answered incorrect_device_code"},
		{name: "device_flow_disabled", status: 200, body: `{"error":"device_flow_disabled"}`, text: "the issuer answered device_flow_disabled"},
		{name: "invalid_request_inside_a_429", status: 429, body: `{"error":"invalid_request"}`, text: "the issuer answered invalid_request"},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newGrantWire(githubCodes(5, 900), reply{status: test.status, body: test.body}, pending())
				g := startGrant(t, w)
				_, _, err := g.Poll(t.Context())
				if fe := grantErr(t, err, forgeapi.CodeValidation, test.status); fe.Message != test.text || fe.Retryable {
					t.Errorf("Poll = message %q, retryable %v, want %q, not retryable", fe.Message, fe.Retryable, test.text)
				}
				_, _, again := g.Poll(t.Context())
				creds.SameAnswer(t, err, again)
				if len(w.polled()) != 1 {
					t.Errorf("the next Poll left %d poll(s), want the same end after 1", len(w.polled()))
				}
			})
		})
	}
}

func TestAWinningPollIsHandedOutOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newGrantWire(githubCodes(5, 900), pending(), githubToken())
		g := startGrant(t, w)
		if rec, won, err := g.Poll(t.Context()); err != nil || won || rec.Kind != forgeapi.CredKindUnknown {
			t.Fatalf("a pending Poll = %v, %v, %v, want the zero record, false, nil", rec.Kind, won, err)
		}
		rec, won, err := g.Poll(t.Context())
		if err != nil || !won {
			t.Fatalf("the winning Poll = %v, %v, want true, nil", won, err)
		}
		want, err := creds.DigestDestination(grantConn(forgeapi.FamilyGitHub), grantOpts(w)...)
		if err != nil {
			t.Fatal(err)
		}
		if rec.Destination != want || rec.Binding != 0 || rec.Revision != 0 || rec.Usability != creds.UsabilityUnmarked {
			t.Errorf("record destination equal %v, binding %d, revision %d, usability %v, want the start's digest, 0, 0, unmarked",
				rec.Destination == want, rec.Binding, rec.Revision, rec.Usability)
		}
		if rec.Family != forgeapi.FamilyGitHub || rec.WebBaseURL != grantWeb || rec.ClientID != "client-1" || rec.Kind != forgeapi.CredKindRotatingOAuth {
			t.Errorf("record = %v %q %q %v, want github, %q, client-1, rotating", rec.Family, rec.WebBaseURL, rec.ClientID, rec.Kind, grantWeb)
		}
		if rec.Token.Reveal() != "ghu_1" || rec.RefreshToken.Reveal() != "ghr_1" || !slices.Equal(rec.Scopes, []string{"repo"}) {
			t.Errorf("record token %q refresh %q scopes %v, want ghu_1, ghr_1, [repo]", rec.Token.Reveal(), rec.RefreshToken.Reveal(), rec.Scopes)
		}
		if rec.Expiry != rec.Issued.Add(8*time.Hour) || rec.RefreshExpiry != rec.Issued.Add(15897600*time.Second) || !rec.IssuerCreated.IsZero() {
			t.Errorf("record expiry %v, refresh expiry %v, issuer created %v, want issued + 8h, issued + 15897600s, zero", rec.Expiry, rec.RefreshExpiry, rec.IssuerCreated)
		}
		sent := w.polled()
		if f := sent[1].form; f.Get("client_id") != "client-1" || f.Get("device_code") != "device-1" || sent[1].header.Get("Authorization") != "" {
			t.Errorf("the poll sent %v with Authorization %q, want client-1, device-1 and no Authorization", f, sent[1].header.Get("Authorization"))
		}
		_, won, err = g.Poll(t.Context())
		if fe := grantErr(t, err, forgeapi.CodeGrantConsumed, 0); won || fe.Kind != forgeapi.KindConflict || fe.Retryable {
			t.Errorf("a Poll after the win = kind %v, retryable %v, want conflict, not retryable", fe.Kind, fe.Retryable)
		}
		g.Close()
		_, _, err = g.Poll(t.Context())
		if codeOf(err) != forgeapi.CodeGrantConsumed || len(w.polled()) != 2 {
			t.Errorf("a Poll after Close = %v with %d poll(s), want consumed with 2", err, len(w.polled()))
		}
	})
}

// TestCloseWaitsForAWinningPollInFlight runs on the real clock: a Close
// blocked on the grant's mutex is not durably blocked, so a synctest bubble
// could not tell it from a deadlock.
func TestCloseWaitsForAWinningPollInFlight(t *testing.T) {
	w := newGrantWire(githubCodes(1, 900), githubToken())
	g := startGrant(t, w)
	entered, release := w.hold()
	defer release()
	type polled struct {
		err error
		rec creds.Record
		won bool
	}
	result := make(chan polled, 1)
	go func() {
		rec, won, err := g.Poll(context.Background())
		result <- polled{rec: rec, won: won, err: err}
	}()
	<-entered
	closed := make(chan struct{})
	go func() {
		g.Close()
		close(closed)
	}()
	select {
	case <-closed:
		t.Fatal("Close returned while a poll's exchange was in flight")
	case <-time.After(100 * time.Millisecond): // Close had time to return, and must not have
	}
	release()
	got := <-result
	<-closed
	if got.err != nil || !got.won || got.rec.Token.Reveal() != "ghu_1" {
		t.Errorf("the poll in flight = %v, %v, want the record, true", got.won, got.err)
	}
	if _, _, err := g.Poll(t.Context()); codeOf(err) != forgeapi.CodeGrantConsumed {
		t.Errorf("a Poll after the win and Close = %v, want consumed", err)
	}
}

// gitlabCodes is a GitLab device-code answer naming page and complete.
func gitlabCodes(page, complete string) string {
	return `{"device_code":"device-1","user_code":"0A44L90H","verification_uri":"` + page + `","verification_uri_complete":"` + complete + `","expires_in":300,"interval":5}`
}

const gitlabWeb = grantWeb + "/gitlab"

func startGitLab(t *testing.T, w *grantWire, extra ...forgeapi.Option) (*creds.DeviceGrant, error) {
	t.Helper()
	conn := forgeapi.Connection{WebBaseURL: gitlabWeb, Family: forgeapi.FamilyGitLab}
	g, err := creds.StartDeviceGrant(t.Context(), conn, forgeapi.FamilyGitLab, creds.GrantRequest{ClientID: "client-1"}, grantOpts(w, extra...)...)
	if err == nil {
		t.Cleanup(g.Close)
	}
	return g, err
}

func TestOffOriginVerificationURIsEndTheGrant(t *testing.T) {
	for _, test := range []struct{ name, page string }{
		{name: "another_origin", page: "https://other.example/gitlab/oauth/device"},
		{name: "a_sibling_mount", page: grantWeb + "/gitlab2/oauth/device"},
		{name: "another_path_on_the_mount", page: gitlabWeb + "/oauth/authorize"},
		{name: "the_web_base_itself", page: gitlabWeb},
		{name: "a_query", page: gitlabWeb + "/oauth/device?next=/x"},
		{name: "a_fragment", page: gitlabWeb + "/oauth/device#x"},
		{name: "userinfo", page: "https://person@forge.example/gitlab/oauth/device"},
		{name: "plain_http", page: "http://forge.example/gitlab/oauth/device"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var buf bytes.Buffer
			w := newGrantWire(gitlabCodes(test.page, ""))
			_, err := startGitLab(t, w, forgeapi.WithLogger(slog.New(slog.NewTextHandler(&buf, nil))))
			grantErr(t, err, forgeapi.CodeGrantUnsupported, http.StatusOK)
			line := buf.String()
			if !strings.Contains(line, "forgeapi device grant refused") || !strings.Contains(line, "family=gitlab") ||
				!strings.Contains(line, "instance="+gitlabWeb) || strings.Contains(line, "oauth/device") || strings.Contains(line, "other.example") {
				t.Errorf("the log = %q, want the refusal with family and instance and no page", line)
			}
		})
	}
	t.Run("the_familys_own_page_starts", func(t *testing.T) {
		g, err := startGitLab(t, newGrantWire(gitlabCodes(gitlabWeb+"/oauth/device", "")))
		if err != nil || g.VerificationURI() != gitlabWeb+"/oauth/device" || g.UserCode() != "0A44L90H" {
			t.Fatalf("StartDeviceGrant = %v, want the grant showing its own page", err)
		}
	})
}

func TestGitLabsCompleteURIIsCarried(t *testing.T) {
	page := gitlabWeb + "/oauth/device"
	g, err := startGitLab(t, newGrantWire(gitlabCodes(page, page+"?user_code=0A44L90H")))
	if err != nil || g.VerificationURIComplete() != page+"?user_code=0A44L90H" {
		t.Errorf("VerificationURIComplete = %q (%v), want the page with the user code", g.VerificationURIComplete(), err)
	}
}

func TestGitHubsCompleteURIIsEmpty(t *testing.T) {
	g := startGrant(t, newGrantWire(githubCodes(5, 900)))
	if got := g.VerificationURIComplete(); got != "" {
		t.Errorf("VerificationURIComplete = %q, want empty: GitHub sends none", got)
	}
}

func TestACompleteURIOnAnotherOriginIsDropped(t *testing.T) {
	page := gitlabWeb + "/oauth/device"
	for _, complete := range []string{"https://other.example/gitlab/oauth/device?user_code=0A44L90H", grantWeb + "/gitlab2/oauth/device?user_code=0A44L90H"} {
		g, err := startGitLab(t, newGrantWire(gitlabCodes(page, complete)))
		if err != nil || g.VerificationURIComplete() != "" || g.VerificationURI() != page {
			t.Errorf("complete %q: StartDeviceGrant = %v, complete %q, want the grant with no complete page", complete, err, g.VerificationURIComplete())
		}
	}
}

func TestACompleteURIWithAnotherUserCodeIsDropped(t *testing.T) {
	page := gitlabWeb + "/oauth/device"
	for _, query := range []string{"?user_code=OTHER", "?user_code=0A44L90H&next=x", "?user_code=0A44L90H&user_code=0A44L90H", "", "?user_code=0A44L90H#x"} {
		g, err := startGitLab(t, newGrantWire(gitlabCodes(page, page+query)))
		if err != nil || g.VerificationURIComplete() != "" {
			t.Errorf("query %q: StartDeviceGrant = %v, complete %q, want none", query, err, g.VerificationURIComplete())
		}
	}
}

func TestAWaitEndsAtTheExpiryOrAtClose(t *testing.T) {
	t.Run("the_expiry", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newGrantWire(githubCodes(300, 30), pending())
			g := startGrant(t, w)
			started := time.Now()
			if want := started.Add(30 * time.Second); !g.Expires().Equal(want) {
				t.Errorf("Expires = %v, want the start plus expires_in, %v", g.Expires(), want)
			}
			_, _, err := g.Poll(t.Context())
			grantErr(t, err, forgeapi.CodeGrantExpired, 0)
			if waited := time.Since(started); waited != 30*time.Second || len(w.polled()) != 0 {
				t.Errorf("Poll returned after %v with %d poll(s), want 30s and none", waited, len(w.polled()))
			}
		})
	})
	t.Run("close", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newGrantWire(githubCodes(300, 3600), pending())
			g := startGrant(t, w)
			done := make(chan error, 1)
			go func() {
				_, _, err := g.Poll(t.Context())
				done <- err
			}()
			synctest.Wait()
			started := time.Now()
			g.Close()
			err := <-done
			if fe := grantErr(t, err, forgeapi.CodeGrantDenied, 0); fe.Message != "the consumer ended the grant before it was approved" {
				t.Errorf("Poll after Close = %q, want the consumer's end", fe.Message)
			}
			if time.Since(started) != 0 || len(w.polled()) != 0 {
				t.Errorf("Close took %v with %d poll(s), want at once and none", time.Since(started), len(w.polled()))
			}
			_, _, again := g.Poll(t.Context())
			grantErr(t, again, forgeapi.CodeGrantDenied, 0)
		})
	})
	t.Run("the_callers_context", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newGrantWire(githubCodes(300, 3600), pending())
			g := startGrant(t, w)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if _, _, err := g.Poll(ctx); !errors.Is(err, context.DeadlineExceeded) || len(w.polled()) != 0 {
				t.Errorf("Poll past its context = %v with %d poll(s), want the deadline and none", err, len(w.polled()))
			}
			if _, _, err := g.Poll(t.Context()); err != nil || len(w.polled()) != 1 {
				t.Errorf("the next Poll = %v with %d poll(s), want nil and one: the grant stays open", err, len(w.polled()))
			}
		})
	})
}

func TestAContextEndingInsideAWinningReadEndsTheGrant(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newGrantWire(githubCodes(5, 900), reply{status: http.StatusOK, cut: true})
		g := startGrant(t, w)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			_, _, err := g.Poll(ctx)
			done <- err
		}()
		time.Sleep(6 * time.Second) // past the first poll's instant, onto its read
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("Poll whose winning read was cut = %v, want context.Canceled", err)
		}
		_, _, err := g.Poll(t.Context())
		grantErr(t, err, forgeapi.CodeValidation, http.StatusOK)
		if n := len(w.polled()); n != 1 {
			t.Errorf("%d poll(s) left, want 1: the device code is spent", n)
		}
	})
}

func TestAPlaintextBaseIsRefusedBeforeTheEndpoint(t *testing.T) {
	w := newGrantWire(githubCodes(5, 900))
	conn := forgeapi.Connection{
		WebBaseURL: "http://forge.example", Family: forgeapi.FamilyGitHub,
		Headers: []forgeapi.Header{{Name: "X-Gateway", Value: masked.NewSecret("gateway-secret")}},
	}
	_, err := creds.StartDeviceGrant(t.Context(), conn, forgeapi.FamilyGitHub, creds.GrantRequest{ClientID: "client-1"},
		grantOpts(w, forgeapi.WithPlaintextHTTP(true), forgeapi.WithPrivateAddresses(true))...)
	if codeOf(err) != forgeapi.CodePlaintextRefused || w.requests() != 0 {
		t.Errorf("StartDeviceGrant over http = %v after %d request(s), want %q and none", err, w.requests(), forgeapi.CodePlaintextRefused)
	}
}

func TestStartDeviceGrantRefusals(t *testing.T) {
	gitlab := forgeapi.Connection{WebBaseURL: grantWeb, Family: forgeapi.FamilyGitLab, APIBaseURL: grantWeb + "/api/v3"}
	for _, test := range []struct {
		name   string
		code   string
		conn   forgeapi.Connection
		family forgeapi.Family
	}{
		{name: "gitea", conn: forgeapi.Connection{WebBaseURL: grantWeb}, family: forgeapi.FamilyGitea, code: forgeapi.CodeGrantUnsupported},
		{name: "no_family", conn: forgeapi.Connection{WebBaseURL: grantWeb}, code: forgeapi.CodeGrantUnsupported},
		{name: "another_family", conn: grantConn(forgeapi.FamilyGitLab), family: forgeapi.FamilyGitHub, code: forgeapi.CodeConnectionInvalid},
		{name: "a_credential", conn: forgeapi.Connection{WebBaseURL: grantWeb, Credential: staticCredential{}}, family: forgeapi.FamilyGitHub, code: forgeapi.CodeConnectionInvalid},
		{name: "anonymous", conn: forgeapi.Connection{WebBaseURL: grantWeb, Anonymous: true}, family: forgeapi.FamilyGitHub, code: forgeapi.CodeConnectionInvalid},
		{name: "an_api_base_destinationof_refuses", conn: gitlab, family: forgeapi.FamilyGitLab, code: forgeapi.CodeConnectionInvalid},
	} {
		t.Run(test.name, func(t *testing.T) {
			w := newGrantWire(githubCodes(5, 900))
			_, err := creds.StartDeviceGrant(t.Context(), test.conn, test.family, creds.GrantRequest{ClientID: "client-1"}, grantOpts(w)...)
			if codeOf(err) != test.code || w.requests() != 0 {
				t.Errorf("StartDeviceGrant = %v after %d request(s), want %q and none", err, w.requests(), test.code)
			}
		})
	}
	t.Run("an_unknown_connection_family_takes_the_grants", func(t *testing.T) {
		w := newGrantWire(githubCodes(5, 900))
		if _, err := creds.StartDeviceGrant(t.Context(), forgeapi.Connection{WebBaseURL: grantWeb}, forgeapi.FamilyGitHub, creds.GrantRequest{ClientID: "client-1"}, grantOpts(w)...); err != nil {
			t.Errorf("StartDeviceGrant over a connection naming no family = %v, want the grant", err)
		}
	})
}

// staticCredential is a consumer credential source, which a grant's own
// connection must not carry.
type staticCredential struct{}

func (staticCredential) Token(context.Context) (string, error) { return "token", nil }
func (staticCredential) Kind() forgeapi.CredKind               { return forgeapi.CredKindStatic }
func (staticCredential) State() forgeapi.CredState             { return forgeapi.CredValid }

func TestTheGrantsTimingIsNotTheCallers(t *testing.T) {
	t.Run("no_field_is_writable", func(t *testing.T) {
		if _, err := exec.LookPath("go"); err != nil {
			t.Skip("the go command is not on PATH, so no module can be built")
		}
		dir := probeModule(t, "grantprobe", "example.com/consumer")
		out, err := goIn(t, dir, "build", "./fields")
		for _, want := range []string{"cannot assign to g.Interval", "cannot assign to g.Expires"} {
			if err == nil || !strings.Contains(out, want) {
				t.Errorf("go build ./fields = %v:\n%s\nwant %q", err, out, want)
			}
		}
	})
	t.Run("two_goroutines_poll_an_interval_apart", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newGrantWire(githubCodes(5, 12), pending())
			g := startGrant(t, w)
			errs := make(chan error, 2)
			for range 2 {
				go func() {
					_, _, err := g.Poll(t.Context())
					errs <- err
				}()
			}
			for range 2 {
				if err := <-errs; err != nil {
					t.Errorf("a concurrent Poll = %v, want nil", err)
				}
			}
			if got := gaps(w.polled()); !slices.Equal(got, []time.Duration{5 * time.Second}) {
				t.Errorf("two concurrent polls left %v apart, want 5s", got)
			}
			_, _, err := g.Poll(t.Context())
			grantErr(t, err, forgeapi.CodeGrantExpired, 0)
			if n := len(w.polled()); n != 2 {
				t.Errorf("%d poll(s) left, want 2: none fits before the expiry", n)
			}
		})
	})
	t.Run("the_interval_reads_without_waiting_for_an_exchange", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newGrantWire(githubCodes(5, 900), slowDown(""))
			g := startGrant(t, w)
			entered, release := w.hold()
			done := make(chan error, 1)
			go func() {
				_, _, err := g.Poll(t.Context())
				done <- err
			}()
			<-entered
			if got := g.Interval(); got != 5*time.Second {
				t.Errorf("Interval during the exchange = %v, want 5s", got)
			}
			release()
			if err := <-done; err != nil || g.Interval() != 10*time.Second {
				t.Errorf("after slow_down: Poll = %v, Interval %v, want nil and 10s", err, g.Interval())
			}
		})
	})
}

func TestAPollReadsTokenType(t *testing.T) {
	token := func(member string) reply {
		return reply{status: http.StatusOK, body: `{"access_token":"t1","refresh_token":"r1","expires_in":7200` + member + `}`}
	}
	for _, test := range []struct {
		name, member string
		won          bool
	}{
		{name: "github_bearer", member: `,"token_type":"bearer"`, won: true},
		{name: "gitlab_bearer", member: `,"token_type":"Bearer"`, won: true},
		{name: "mac", member: `,"token_type":"mac"`},
		{name: "absent"},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newGrantWire(githubCodes(5, 900), token(test.member))
				g := startGrant(t, w)
				_, won, err := g.Poll(t.Context())
				if test.won {
					if err != nil || !won {
						t.Errorf("Poll = %v, %v, want the record", won, err)
					}
					return
				}
				grantErr(t, err, forgeapi.CodeValidation, http.StatusOK)
				if _, _, again := g.Poll(t.Context()); codeOf(again) != forgeapi.CodeValidation || len(w.polled()) != 1 {
					t.Errorf("the next Poll = %v after %d poll(s), want the grant ended after one", again, len(w.polled()))
				}
			})
		})
	}
}

func TestAGrantedTokenIsHeldToTheStoredBounds(t *testing.T) {
	for _, test := range []struct {
		name, body string
		kind       forgeapi.CredKind
	}{
		{name: "a_static_token", body: `{"access_token":"t1","token_type":"bearer"}`, kind: forgeapi.CredKindStatic},
		{name: "an_oversized_token", body: `{"access_token":"` + strings.Repeat("t", 8193) + `","refresh_token":"r1","expires_in":7200,"token_type":"bearer"}`},
		{name: "an_expiry_with_no_refresh_token", body: `{"access_token":"t1","expires_in":7200,"token_type":"bearer"}`},
		{name: "a_refresh_token_with_no_expiry", body: `{"access_token":"t1","refresh_token":"r1","token_type":"bearer"}`},
		{name: "a_zero_lifetime", body: `{"access_token":"t1","refresh_token":"r1","expires_in":0,"token_type":"bearer"}`},
		{name: "a_scope_with_a_quote", body: `{"access_token":"t1","token_type":"bearer","scope":"re\"po"}`},
		{name: "no_body", body: ``},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := startGrant(t, newGrantWire(githubCodes(5, 900), reply{status: http.StatusOK, body: test.body}))
				rec, won, err := g.Poll(t.Context())
				if test.kind != forgeapi.CredKindUnknown {
					if err != nil || !won || rec.Kind != test.kind || !rec.Expiry.IsZero() || !rec.RefreshToken.IsZero() {
						t.Errorf("Poll = %v %v %v, want a %v record with no expiry or refresh token", rec.Kind, won, err, test.kind)
					}
					return
				}
				grantErr(t, err, forgeapi.CodeValidation, http.StatusOK)
			})
		})
	}
}

func TestAGrantedGitLabRecordKeepsCreatedAt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		page := gitlabWeb + "/oauth/device"
		w := newGrantWire(gitlabCodes(page, ""), reply{
			status: http.StatusOK,
			body:   `{"access_token":"t1","refresh_token":"r1","expires_in":7200,"token_type":"Bearer","scope":"api","created_at":1607635748}`,
		})
		g, err := startGitLab(t, w)
		if err != nil {
			t.Fatal(err)
		}
		rec, won, err := g.Poll(t.Context())
		if err != nil || !won {
			t.Fatalf("Poll = %v, %v, want the record", won, err)
		}
		if want := time.Unix(1607635748, 0).UTC(); !rec.IssuerCreated.Equal(want) || rec.Expiry != rec.Issued.Add(7200*time.Second) {
			t.Errorf("IssuerCreated %v, Expiry %v, want %v and the receipt plus 7200s", rec.IssuerCreated, rec.Expiry, want)
		}
		if rec.WebBaseURL != gitlabWeb || rec.Family != forgeapi.FamilyGitLab {
			t.Errorf("record names %v %q, want gitlab %q", rec.Family, rec.WebBaseURL, gitlabWeb)
		}
	})
}

func TestEveryGrantFailureIsTheSources(t *testing.T) {
	refuseThePoll := forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(_ context.Context, a forgeapi.Attempt) error {
		if a.Op == "Poll" {
			return errors.New("held by the consumer")
		}
		return nil
	}})
	for _, test := range []struct {
		name   string
		code   string
		kind   forgeapi.ErrorKind
		opts   []forgeapi.Option
		poll   []reply
		status int
		retry  bool
	}{
		{name: "a_denial", poll: []reply{{status: 400, body: `{"error":"access_denied"}`}}, code: forgeapi.CodeGrantDenied, kind: forgeapi.KindForbidden, status: 400},
		{name: "a_github_denial_inside_a_200", poll: []reply{{status: 200, body: `{"error":"access_denied"}`}}, code: forgeapi.CodeGrantDenied, kind: forgeapi.KindForbidden, status: 200},
		{name: "an_expired_token", poll: []reply{{status: 400, body: `{"error":"expired_token"}`}}, code: forgeapi.CodeGrantExpired, kind: forgeapi.KindUnauthorized, status: 400},
		{name: "a_refused_grant", poll: []reply{{status: 400, body: `{"error":"invalid_grant"}`}}, code: forgeapi.CodeValidation, kind: forgeapi.KindUpstream, status: 400},
		{name: "a_refused_client", poll: []reply{{status: 401, body: `{"error":"invalid_client"}`}}, code: forgeapi.CodeValidation, kind: forgeapi.KindUpstream, status: 401},
		{name: "a_tokenless_success", poll: []reply{{status: 200, body: `{}`}}, code: forgeapi.CodeValidation, kind: forgeapi.KindUpstream, status: 200},
		{name: "a_held_throttle", poll: []reply{{status: 429, body: `{}`, header: []string{"Retry-After", "30"}}}, code: "", kind: forgeapi.KindRateLimited, status: 429, retry: true},
		{name: "a_server_failure", poll: []reply{{status: 502, body: `bad gateway`}}, code: "", kind: forgeapi.KindTransient, status: 502, retry: true},
		{name: "a_not_found_with_no_member", poll: []reply{{status: 404, body: `{}`}}, code: forgeapi.CodeValidation, kind: forgeapi.KindUpstream, status: 404, retry: true},
		{name: "a_redirect", poll: []reply{{status: 302, body: ``, header: []string{"Location", grantWeb + "/x"}}}, code: forgeapi.CodeValidation, kind: forgeapi.KindUpstream, status: 302, retry: true},
		{name: "a_lost_answer", poll: []reply{reset}, code: forgeapi.CodeUnreachable, kind: forgeapi.KindTransient, retry: true},
		{name: "a_refused_dial", poll: []reply{refusedDial}, code: forgeapi.CodeUnreachable, kind: forgeapi.KindTransient, retry: true},
		{name: "a_before_refusal", poll: []reply{pending()}, opts: []forgeapi.Option{refuseThePoll}, code: forgeapi.CodeAttemptRefused, kind: forgeapi.KindUnknown},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newGrantWire(githubCodes(5, 900), test.poll...)
				g := startGrant(t, w, test.opts...)
				_, _, err := g.Poll(t.Context())
				if fe := grantErr(t, err, test.code, test.status); fe.Kind != test.kind || fe.Retryable != test.retry {
					t.Errorf("Poll = kind %v, retryable %t, want %v, %t", fe.Kind, fe.Retryable, test.kind, test.retry)
				}
				if test.code == forgeapi.CodeAttemptRefused && (g.Interval() != 5*time.Second || len(w.polled()) != 0) {
					t.Errorf("a refused attempt left Interval %v after %d poll(s), want 5s and none", g.Interval(), len(w.polled()))
				}
			})
		})
	}
	for _, test := range []struct {
		name, code string
		kind       forgeapi.ErrorKind
		start      reply
		status     int
		retry      bool
	}{
		{name: "the_start_refused", start: reply{status: 400, body: `{"error":"invalid_client"}`}, code: forgeapi.CodeValidation, kind: forgeapi.KindUpstream, status: 400},
		{name: "the_start_refused_inside_a_200", start: reply{status: 200, body: `{"error":"unauthorized_client"}`}, code: forgeapi.CodeValidation, kind: forgeapi.KindUpstream, status: 200},
		{name: "the_start_throttled", start: reply{status: 429, body: `{}`, header: []string{"Retry-After", "30"}}, code: "", kind: forgeapi.KindRateLimited, status: 429, retry: true},
		{name: "the_start_failed", start: reply{status: 503, body: `down`}, code: "", kind: forgeapi.KindTransient, status: 503, retry: true},
		{name: "the_start_not_found", start: reply{status: 404, body: `{"message":"Not Found"}`}, code: forgeapi.CodeValidation, kind: forgeapi.KindUpstream, status: 404},
		{name: "the_start_issued_no_codes", start: reply{status: 200, body: `{"device_code":"d","user_code":"u","verification_uri":"` + grantWeb + `/login/device"}`}, code: forgeapi.CodeValidation, kind: forgeapi.KindUpstream, status: 200},
		{name: "the_start_never_left", start: refusedDial, code: forgeapi.CodeUnreachable, kind: forgeapi.KindTransient, retry: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			w := newGrantWire("")
			w.start = test.start
			_, err := creds.StartDeviceGrant(t.Context(), grantConn(forgeapi.FamilyGitHub), forgeapi.FamilyGitHub, creds.GrantRequest{ClientID: "client-1"}, grantOpts(w)...)
			if fe := grantErr(t, err, test.code, test.status); fe.Kind != test.kind || fe.Retryable != test.retry {
				t.Errorf("StartDeviceGrant = kind %v, retryable %t, want %v, %t", fe.Kind, fe.Retryable, test.kind, test.retry)
			}
		})
	}
}

// A denied poll carries its answer's own figures, and a later Poll, which
// sends nothing, answers that denial again, its status and figures included,
// after Close and after the codes' expiry too.
func TestADevicePollDenialKeepsItsAnswersFigures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		denial := reply{status: 400, body: `{"error":"access_denied"}`, header: []string{"X-RateLimit-Resource", "core", "X-RateLimit-Remaining", "4321"}}
		w := newGrantWire(githubCodes(5, 900), denial)
		g := startGrant(t, w)
		_, _, err := g.Poll(t.Context())
		if fe := grantErr(t, err, forgeapi.CodeGrantDenied, 400); fe.Pool != "core" || fe.Remaining != 4321 {
			t.Errorf("Poll = %v (Pool %q, Remaining %d), want Pool core, Remaining 4321", err, fe.Pool, fe.Remaining)
		}
		_, _, again := g.Poll(t.Context())
		creds.SameAnswer(t, err, again)
		g.Close()
		_, _, closed := g.Poll(t.Context())
		creds.SameAnswer(t, err, closed)
		time.Sleep(time.Until(g.Expires()) + time.Second)
		_, _, expired := g.Poll(t.Context())
		creds.SameAnswer(t, err, expired)
		if n := len(w.polled()); n != 1 {
			t.Errorf("the wire saw %d poll(s), want 1", n)
		}
	})
}

// grantHandler is a log handler that calls the grant it watches on every
// line, as an observer may call any method of the library.
type grantHandler struct {
	grant *atomic.Pointer[creds.DeviceGrant]
	lines *atomic.Int32
}

func (grantHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h grantHandler) Handle(context.Context, slog.Record) error {
	if g := h.grant.Load(); g != nil {
		h.lines.Add(1)
		_ = g.Interval()
		g.Close()
	}
	return nil
}
func (h grantHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h grantHandler) WithGroup(string) slog.Handler      { return h }

// TestAGrantsObserversRunAfterItsLock runs on the real clock: an observer
// waiting on the grant's mutex is not durably blocked, so a synctest bubble
// would hang where this test's timer fails.
func TestAGrantsObserversRunAfterItsLock(t *testing.T) {
	for _, deferred := range []bool{false, true} {
		name := map[bool]string{false: "direct", true: "deferred"}[deferred]
		t.Run(name, func(t *testing.T) {
			h := grantHandler{grant: &atomic.Pointer[creds.DeviceGrant]{}, lines: &atomic.Int32{}}
			w := newGrantWire(githubCodes(1, 900), pending())
			g := startGrant(t, w, forgeapi.WithLogger(slog.New(h)))
			h.grant.Store(g)
			var e creds.Events
			view := g
			if deferred {
				view = g.Deferred(&e)
			}
			done := make(chan error, 1)
			go func() {
				_, _, err := view.Poll(t.Context())
				done <- err
			}()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("Poll = %v, want nil", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Poll did not return: an observer ran under the grant's lock")
			}
			if deferred {
				if n := h.lines.Load(); n != 0 {
					t.Errorf("%d line(s) ran before Deliver, want none", n)
				}
				e.Deliver()
			}
			if h.lines.Load() == 0 {
				t.Fatal("no observer ran for the poll's exchange")
			}
			_, _, err := g.Poll(t.Context())
			grantErr(t, err, forgeapi.CodeGrantDenied, 0)
		})
	}
}

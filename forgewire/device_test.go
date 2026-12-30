package forgewire

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/go/core/masked"
)

const dotCom = "https://github.com"

// deviceWire answers github.com's device-code and token endpoints in
// process, each poll with the next of polls, the last repeating, and sends
// every other request to api, a githubtest fake, where one is set.
type deviceWire struct {
	api *url.URL
	// hold and pollHold, where set, keep each device-code request and each
	// poll waiting until they close, counting it in entered first.
	hold     chan struct{}
	pollHold chan struct{}
	entered  chan struct{}
	codes    string
	polls    []string
	sent     []string
	n        int
	mu       sync.Mutex
}

func newDeviceWire(codes string, polls ...string) *deviceWire {
	return &deviceWire{codes: codes, polls: polls}
}

// codesOf is a device-code answer naming page as the verification page.
func codesOf(page string, interval, expires int) string {
	return `{"device_code":"device-1","user_code":"WDJB-MJHT","verification_uri":"` + page +
		`","expires_in":` + strconv.Itoa(expires) + `,"interval":` + strconv.Itoa(interval) + `}`
}

const (
	pendingPoll   = `{"error":"authorization_pending"}`
	serverFailure = `<html>down</html>`
	tokenPoll     = `{"access_token":"ghu_device","refresh_token":"ghr_device","expires_in":28800,"refresh_token_expires_in":15897600,"token_type":"bearer","scope":"repo"}`
)

func (w *deviceWire) RoundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
	}
	answer := func(status int, s string) *http.Response {
		return &http.Response{
			StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(s)), Request: r, ContentLength: -1,
		}
	}
	if hold := w.holding(r.URL.Path); hold != nil {
		w.entered <- struct{}{}
		<-hold
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	switch r.URL.Path {
	case "/login/device/code":
		w.sent = append(w.sent, "start")
		return answer(http.StatusOK, w.codes), nil
	case "/login/oauth/access_token":
		form, _ := url.ParseQuery(string(body))
		if form.Get("grant_type") != "urn:ietf:params:oauth:grant-type:device_code" {
			return answer(http.StatusBadRequest, `{"error":"unsupported_grant_type"}`), nil
		}
		w.sent = append(w.sent, "poll")
		rep := pendingPoll
		if len(w.polls) > 0 {
			rep = w.polls[min(w.n, len(w.polls)-1)]
			w.n++
		}
		status := http.StatusOK
		switch {
		case rep == serverFailure:
			status = http.StatusServiceUnavailable
		case strings.Contains(rep, `"error"`):
			status = http.StatusBadRequest
		}
		return answer(status, rep), nil
	}
	if w.api == nil {
		return answer(http.StatusNotFound, `{"message":"Not Found"}`), nil
	}
	out := r.Clone(r.Context())
	out.Body = io.NopCloser(strings.NewReader(string(body)))
	out.URL.Scheme, out.URL.Host, out.Host = "http", w.api.Host, ""
	return http.DefaultTransport.RoundTrip(out)
}

func (w *deviceWire) holding(path string) chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch path {
	case "/login/device/code":
		return w.hold
	case "/login/oauth/access_token":
		return w.pollHold
	}
	return nil
}

// count is how many requests of what ("start" or "poll") left.
func (w *deviceWire) count(what string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, s := range w.sent {
		if s == what {
			n++
		}
	}
	return n
}

func (w *deviceWire) options() []forgeapi.Option {
	return []forgeapi.Option{forgeapi.WithWireTransport(w), forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler))}
}

var deviceRequest = creds.GrantRequest{ClientID: "client-1", Scopes: []string{"repo"}}

func deviceDraft(key string) *Draft {
	return &Draft{Key: key, Connection: forgeapi.Connection{WebBaseURL: dotCom, Family: forgeapi.FamilyGitHub}}
}

// deviceConnector is a Connector over store reaching w, with mod applied.
func deviceConnector(t *testing.T, store *app, w *deviceWire, mod func(*Config)) *Connector {
	t.Helper()
	return forgeConnector(t, store, func(cfg *Config) {
		cfg.ClientOptions = w.options()
		if mod != nil {
			mod(cfg)
		}
	})
}

func mustStart(t *testing.T, c *Connector, caller Caller, d *Draft) Device {
	t.Helper()
	dev, err := c.StartDevice(t.Context(), caller, d, deviceRequest)
	if err != nil {
		t.Fatalf("StartDevice = %v", err)
	}
	t.Cleanup(func() { _ = c.CancelDevice(caller, dev.Handle) })
	return dev
}

// awaitDevice reads caller's sign-in id until it leaves DevicePolling, at
// most ten seconds.
func awaitDevice(t *testing.T, c *Connector, caller Caller, id string) Device {
	t.Helper()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	deadline := time.Now().Add(10 * time.Second)
	for {
		dev, err := c.ReadDevice(caller, id)
		if err != nil {
			t.Fatalf("ReadDevice = %v", err)
		}
		if dev.State != DevicePolling || time.Now().After(deadline) {
			return dev
		}
		<-tick.C
	}
}

// approved is a github.com sign-in for key the person approved, checked
// with its ticket, over a Connector on store.
type approved struct {
	c      *Connector
	f      *githubtest.Fake
	w      *deviceWire
	d      *Draft
	ticket string
}

// newApproved starts a sign-in for key "forge" over a wire whose every
// poll, the first a second after the start, wins, then checks the granted
// credential. It runs in parallel with the other tests that wait on a
// poll.
func newApproved(t *testing.T, store *app, mod func(*Config)) *approved {
	t.Helper()
	return newApprovedFor(t, store, mod, person, deviceDraft("forge"))
}

func newApprovedFor(t *testing.T, store *app, mod func(*Config), caller Caller, d *Draft) *approved {
	t.Helper()
	t.Parallel()
	f := githubtest.New(t, forgeapi.ProductGitHubCom)
	f.SetUser(&githubtest.User{Login: "person", ID: 7})
	w := newDeviceWire(codesOf(dotCom+"/login/device", 1, 900), tokenPoll)
	w.api, _ = url.Parse(f.APIURL())
	a := &approved{c: deviceConnector(t, store, w, mod), f: f, w: w, d: d}
	a.d.Credential.Device = a.approve(t, caller, d)
	a.ticket = mustCheck(t, a.c, caller, a.d).Ticket
	return a
}

// approve starts one more sign-in for d by caller and answers its handle
// once the grant is approved.
func (a *approved) approve(t *testing.T, caller Caller, d *Draft) string {
	t.Helper()
	start := *d
	start.Credential = Credential{}
	dev := mustStart(t, a.c, caller, &start)
	if got := awaitDevice(t, a.c, caller, dev.Handle); got.State != DeviceGranted {
		t.Fatalf("Setup: the sign-in reads %v (%v); want granted", got.State, got.Err)
	}
	return dev.Handle
}

func grantCode(err error) string {
	if fe, ok := errors.AsType[*forgeapi.Error](err); ok {
		return fe.Code
	}
	return ""
}

func TestADeviceSignInSavesTheGrantedCredential(t *testing.T) {
	store := testStore(t)
	a := newApproved(t, store, nil)
	second := mustCheck(t, a.c, person, a.d).Ticket
	v := mustSave(t, a.c, store, a.d, a.ticket, "work")
	r := mustLoad(t, store, "forge").Record
	t.Run("the granted credential is stored for its account", func(t *testing.T) {
		if r.Kind != forgeapi.CredKindRotatingOAuth || r.Token.Reveal() != "ghu_device" || r.RefreshToken.Reveal() != "ghr_device" ||
			r.ClientID != "client-1" || r.Account != "person" || r.Family != forgeapi.FamilyGitHub || r.WebBaseURL != dotCom || VersionOf(r.Binding) != v {
			t.Errorf("record = %v %q %q %q %q %v %q; want the grant's rotating token for person at %v", r.Kind, r.Token.Reveal(),
				r.RefreshToken.Reveal(), r.ClientID, r.Account, r.Family, r.WebBaseURL, v)
		}
	})
	t.Run("the sign-in reads saved", func(t *testing.T) {
		if dev := readState(t, a); dev.State != DeviceSaved || dev.Version != v {
			t.Errorf("ReadDevice = %v %v; want saved at %v", dev.State, dev.Version, v)
		}
	})
	t.Run("the same request again answers the same version", func(t *testing.T) {
		requests := len(a.f.Requests())
		_, stores := store.counts()
		if again := mustSave(t, a.c, store, a.d, a.ticket, "work"); again != v {
			t.Errorf("Save again = %v; want %v", again, v)
		}
		if _, n := store.counts(); len(a.f.Requests()) != requests || n != stores {
			t.Errorf("Save again sent %d requests and wrote %d credentials; want none", len(a.f.Requests())-requests, n-stores)
		}
	})
	t.Run("another request is refused as consumed", func(t *testing.T) {
		if _, err := a.c.Save(t.Context(), person, a.d, second, store.save("x")); !errors.Is(err, ErrGrantConsumed) || grantCode(err) != forgeapi.CodeGrantConsumed {
			t.Errorf("Save with a second check's ticket = %v; want ErrGrantConsumed", err)
		}
		if _, err := a.c.Check(t.Context(), person, a.d); !errors.Is(err, ErrGrantConsumed) {
			t.Errorf("Check after the save = %v; want ErrGrantConsumed", err)
		}
	})
	if n := a.w.count("poll"); n != 1 {
		t.Errorf("the poller sent %d polls; want 1", n)
	}
}

// inBubble is a Connector on a fresh store reaching a wire with no forge
// API behind it, for a test run inside a synctest bubble.
func inBubble(t *testing.T, codes string, polls ...string) (*Connector, *deviceWire, *app) {
	t.Helper()
	w := newDeviceWire(codes, polls...)
	store := testStore(t)
	return deviceConnector(t, store, w, nil), w, store
}

func TestReadingASignInSendsNoPoll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, w, _ := inBubble(t, codesOf(dotCom+"/login/device", 5, 900))
		dev := mustStart(t, c, person, deviceDraft("forge"))
		var readers sync.WaitGroup
		for range 20 {
			readers.Go(func() {
				for range 120 {
					if _, err := c.ReadDevice(person, dev.Handle); err != nil {
						t.Errorf("ReadDevice = %v", err)
						return
					}
					time.Sleep(100 * time.Millisecond)
				}
			})
		}
		readers.Wait()
		if n := w.count("poll"); n != 2 {
			t.Errorf("12 s of reads at a 5 s interval sent %d polls; want 2", n)
		}
		if err := c.CancelDevice(person, dev.Handle); err != nil {
			t.Fatalf("CancelDevice = %v", err)
		}
		time.Sleep(time.Minute)
		if n := w.count("poll"); n != 2 {
			t.Errorf("a cancelled sign-in sent %d polls; want 2", n)
		}
		if _, err := c.ReadDevice(person, dev.Handle); !errors.Is(err, ErrDeviceNotFound) {
			t.Errorf("ReadDevice after the cancel = %v; want ErrDeviceNotFound", err)
		}
	})
}

func TestASlowDownWidensThePollersInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, w, _ := inBubble(t, codesOf(dotCom+"/login/device", 5, 900), `{"error":"slow_down","interval":2}`, pendingPoll)
		dev := mustStart(t, c, person, deviceDraft("forge"))
		time.Sleep(6 * time.Second)
		if got, _ := c.ReadDevice(person, dev.Handle); got.Interval != 10*time.Second {
			t.Errorf("Interval after slow_down stating 2 s = %v; want 10s", got.Interval)
		}
		time.Sleep(8 * time.Second)
		if n := w.count("poll"); n != 1 {
			t.Errorf("polls 14 s after the start = %d; want 1, the next due at 15 s", n)
		}
		time.Sleep(2 * time.Second)
		if n := w.count("poll"); n != 2 {
			t.Errorf("polls 16 s after the start = %d; want 2", n)
		}
	})
}

func TestASignInEndsWithItsGrant(t *testing.T) {
	for _, test := range []struct {
		name  string
		code  string
		polls []string
		wait  time.Duration
	}{
		{name: "the person declined", polls: []string{`{"error":"access_denied"}`}, wait: 6 * time.Second, code: forgeapi.CodeGrantDenied},
		{name: "the codes expired", polls: []string{pendingPoll}, wait: 31 * time.Second, code: forgeapi.CodeGrantExpired},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, _, _ := inBubble(t, codesOf(dotCom+"/login/device", 5, 30), test.polls...)
				d := deviceDraft("forge")
				dev := mustStart(t, c, person, d)
				time.Sleep(test.wait)
				got, err := c.ReadDevice(person, dev.Handle)
				if err != nil || got.State != DeviceEnded || grantCode(got.Err) != test.code {
					t.Errorf("ReadDevice = %v %v, %v; want ended with %s", got.State, got.Err, err, test.code)
				}
				d.Credential.Device = dev.Handle
				if _, err := c.Check(t.Context(), person, d); grantCode(err) != test.code {
					t.Errorf("Check = %v; want %s", err, test.code)
				}
				if _, err := c.Save(t.Context(), person, d, "ticket", noSave); grantCode(err) != test.code {
					t.Errorf("Save = %v; want %s", err, test.code)
				}
			})
		})
	}
}

func TestASignInIsItsCallersAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, w, _ := inBubble(t, codesOf(dotCom+"/login/device", 5, 900))
		d := deviceDraft("forge")
		dev := mustStart(t, c, person, d)
		d.Credential.Device = dev.Handle
		if _, err := c.Check(t.Context(), person, d); !errors.Is(err, ErrDevicePending) {
			t.Errorf("Check before the approval = %v; want ErrDevicePending", err)
		}
		if _, err := c.Save(t.Context(), person, d, "ticket", noSave); !errors.Is(err, ErrDevicePending) {
			t.Errorf("Save before the approval = %v; want ErrDevicePending", err)
		}
		for _, test := range []struct {
			caller Caller
			name   string
			id     string
		}{
			{name: "another principal", caller: Caller{Principal: "other", Session: person.Session}, id: dev.Handle},
			{name: "another session", caller: Caller{Principal: person.Principal, Session: "s2"}, id: dev.Handle},
			{name: "an unknown handle", caller: person, id: handleID()},
		} {
			other := *d
			other.Credential.Device = test.id
			if _, err := c.ReadDevice(test.caller, test.id); !errors.Is(err, ErrDeviceNotFound) {
				t.Errorf("%s: ReadDevice = %v; want ErrDeviceNotFound", test.name, err)
			}
			if _, err := c.Check(t.Context(), test.caller, &other); !errors.Is(err, ErrDeviceNotFound) {
				t.Errorf("%s: Check = %v; want ErrDeviceNotFound", test.name, err)
			}
			if _, err := c.Save(t.Context(), test.caller, &other, "ticket", noSave); !errors.Is(err, ErrDeviceNotFound) {
				t.Errorf("%s: Save = %v; want ErrDeviceNotFound", test.name, err)
			}
			if err := c.CancelDevice(test.caller, test.id); !errors.Is(err, ErrDeviceNotFound) {
				t.Errorf("%s: CancelDevice = %v; want ErrDeviceNotFound", test.name, err)
			}
		}
		if got, err := c.ReadDevice(person, dev.Handle); err != nil || got.State != DevicePolling {
			t.Errorf("the owner's ReadDevice = %v, %v; want polling, untouched by the others", got.State, err)
		}
		if n := w.count("start"); n != 1 {
			t.Errorf("starts sent = %d; want 1", n)
		}
	})
}

func TestStartDeviceHoldsItsBounds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, w, _ := inBubble(t, codesOf(dotCom+"/login/device", 5, 60))
		start := func(principal string) (Device, error) {
			return c.StartDevice(t.Context(), Caller{Principal: principal, Session: "s"}, deviceDraft("forge"), deviceRequest)
		}
		var first Device
		for i := range devicesPerPrincipal {
			dev, err := start("p00")
			if err != nil {
				t.Fatalf("start %d = %v", i, err)
			}
			if i == 0 {
				first = dev
			}
		}
		sent := w.count("start")
		if _, err := start("p00"); !errors.Is(err, ErrDeviceBusy) || w.count("start") != sent {
			t.Errorf("a 17th start by one principal = %v with %d sent; want ErrDeviceBusy and none", err, w.count("start")-sent)
		}
		if err := c.CancelDevice(Caller{Principal: "p00", Session: "s"}, first.Handle); err != nil {
			t.Fatalf("CancelDevice = %v", err)
		}
		if _, err := start("p00"); err != nil {
			t.Errorf("a start after a cancel = %v; want it held", err)
		}
		for p := 1; p < devicesPerProcess/devicesPerPrincipal; p++ {
			for range devicesPerPrincipal {
				if _, err := start("p" + strconv.Itoa(p+10)); err != nil {
					t.Fatalf("start by principal %d = %v", p, err)
				}
			}
		}
		if _, err := start("late"); !errors.Is(err, ErrDeviceBusy) {
			t.Errorf("a start over the process bound = %v; want ErrDeviceBusy", err)
		}
		time.Sleep(time.Minute)
		if _, err := start("late"); !errors.Is(err, ErrDeviceBusy) {
			t.Errorf("a start once every grant expired, before the grace = %v; want ErrDeviceBusy", err)
		}
		time.Sleep(deviceSweepGrace)
		dev, err := start("late")
		if err != nil {
			t.Fatalf("a start once the expired sign-ins were swept = %v; want it held", err)
		}
		if err := c.CancelDevice(Caller{Principal: "late", Session: "s"}, dev.Handle); err != nil {
			t.Errorf("CancelDevice = %v", err)
		}
	})
}

func TestStartDeviceRefusesBeforeAnyRequest(t *testing.T) {
	c, w, store := inBubble(t, codesOf(dotCom+"/login/device", 5, 900))
	saveToken(t, store, "kept", forgeapi.Connection{WebBaseURL: "https://ghe.example", Family: forgeapi.FamilyGitHub}, w.options(), "ghp_saved")
	for _, test := range []struct {
		mod  func(*Draft)
		want error
		name string
	}{
		{name: "no key", mod: func(d *Draft) { d.Key = "" }, want: ErrDraftInvalid},
		{name: "a token", mod: func(d *Draft) { d.Credential.Token = masked.NewSecret("ghp_one") }, want: ErrDraftInvalid},
		{name: "an App key", mod: func(d *Draft) { d.Credential.App = &AppKey{} }, want: ErrDraftInvalid},
		{name: "a handle", mod: func(d *Draft) { d.Credential.Device = "handle" }, want: ErrDraftInvalid},
		{name: "a kept credential", mod: func(d *Draft) { d.Keep.Credential = true }, want: ErrDraftInvalid},
		{name: "a connection credential", mod: func(d *Draft) { d.Connection.Anonymous = true }, want: ErrDraftInvalid},
		{name: "a kept header for another destination", want: ErrSecretRetarget, mod: func(d *Draft) {
			d.Key, d.Keep.Headers = "kept", []string{"X-Gateway"}
			d.Connection.Headers = []forgeapi.Header{{Name: "X-Gateway", Value: masked.NewSecret("gw")}}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := deviceDraft("forge")
			test.mod(d)
			if _, err := c.StartDevice(t.Context(), person, d, deviceRequest); !errors.Is(err, test.want) {
				t.Errorf("StartDevice = %v; want %v", err, test.want)
			}
		})
	}
	if n := w.count("start"); n != 0 {
		t.Errorf("starts sent = %d; want 0", n)
	}
	t.Run("a family with no device grant", func(t *testing.T) {
		d := deviceDraft("forge")
		d.Connection = forgeapi.Connection{WebBaseURL: "https://gitea.example", Family: forgeapi.FamilyGitea}
		if _, err := c.StartDevice(t.Context(), person, d, deviceRequest); grantCode(err) != forgeapi.CodeGrantUnsupported {
			t.Errorf("StartDevice = %v; want %s", err, forgeapi.CodeGrantUnsupported)
		}
	})
	for _, page := range []string{"https://evil.example/login/device", dotCom + "/other/login/device", "http://github.com/login/device"} {
		t.Run("a verification page at "+page, func(t *testing.T) {
			c, _, _ := inBubble(t, codesOf(page, 5, 900))
			if _, err := c.StartDevice(t.Context(), person, deviceDraft("forge"), deviceRequest); grantCode(err) != forgeapi.CodeGrantUnsupported {
				t.Errorf("StartDevice = %v; want %s", err, forgeapi.CodeGrantUnsupported)
			}
			if len(c.devices.held) != 0 || len(c.devices.starting) != 0 {
				t.Errorf("a refused start holds %d handles and %d reservations; want none", len(c.devices.held), len(c.devices.starting))
			}
		})
	}
}

func TestADeviceRetargetAsksTheSaveAuthority(t *testing.T) {
	w := newDeviceWire(codesOf(dotCom+"/login/device", 5, 900))
	store := testStore(t)
	saveToken(t, store, "kept", forgeapi.Connection{WebBaseURL: "https://ghe.example", Family: forgeapi.FamilyGitHub}, w.options(), "ghp_saved")
	c := deviceConnector(t, store, w, func(cfg *Config) {
		cfg.Authorize = func(context.Context, string) error { return errNoSaveAuthority }
	})
	d := deviceDraft("kept")
	d.Keep.Headers = []string{"X-Gateway"}
	d.Connection.Headers = []forgeapi.Header{{Name: "X-Gateway", Value: masked.NewSecret("gw")}}
	if _, err := c.StartDevice(t.Context(), Caller{Principal: person.Principal, Session: person.Session, Retarget: true}, d, deviceRequest); !errors.Is(err, errNoSaveAuthority) {
		t.Errorf("StartDevice = %v; want Authorize's refusal", err)
	}
	if n := w.count("start"); n != 0 || len(c.devices.starting) != 0 {
		t.Errorf("starts sent = %d with %d reservations; want none", n, len(c.devices.starting))
	}
}

func TestStartDeviceAnswersTheStoresRefusal(t *testing.T) {
	w := newDeviceWire(codesOf(dotCom+"/login/device", 5, 900))
	store := testStore(t)
	c := deviceConnector(t, store, w, nil)
	if _, err := c.StartDevice(t.Context(), person, deviceDraft("a\x01b"), deviceRequest); !errors.Is(err, ErrDraftInvalid) {
		t.Errorf("StartDevice of a key the store refuses = %v; want ErrDraftInvalid", err)
	}
	store.setLoadErr(errStoreFault)
	_, err := c.StartDevice(t.Context(), person, deviceDraft("forge"), deviceRequest)
	if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodeStoreFailed || fe.Op != opStartDevice {
		t.Errorf("StartDevice over a store that does not read = %v; want a store failure of StartDevice", err)
	}
	if n := w.count("start"); n != 0 {
		t.Errorf("starts sent = %d; want 0", n)
	}
}

func TestAMovedEntryEndsTheSignIn(t *testing.T) {
	t.Run("a removal through the Connector", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c, w, store := inBubble(t, codesOf(dotCom+"/login/device", 5, 900))
			rec := saveToken(t, store, "forge", deviceDraft("forge").Connection, w.options(), "ghp_saved")
			dev := mustStart(t, c, person, deviceDraft("forge"))
			if _, err := c.Remove(t.Context(), person, "forge", VersionOf(rec.Binding), store.remove); err != nil {
				t.Fatalf("Remove = %v", err)
			}
			synctest.Wait()
			got, _ := c.ReadDevice(person, dev.Handle)
			if got.State != DeviceEnded || !errors.Is(got.Err, ErrConnectionChanged) {
				t.Errorf("ReadDevice after the removal = %v %v; want ended, ErrConnectionChanged", got.State, got.Err)
			}
			time.Sleep(time.Minute)
			if n := w.count("poll"); n != 0 {
				t.Errorf("polls after the removal = %d; want 0", n)
			}
		})
	})
	for _, test := range []struct {
		mod  func(*testing.T, *app, *Draft, []forgeapi.Option)
		name string
	}{
		{name: "another writer saved the key", mod: func(t *testing.T, s *app, d *Draft, opts []forgeapi.Option) {
			saveToken(t, s, "forge", d.Connection, opts, "ghp_other")
		}},
		{name: "a draft for another key", mod: func(_ *testing.T, _ *app, d *Draft, _ []forgeapi.Option) { d.Key = "other" }},
		{name: "a draft for another destination", mod: func(_ *testing.T, _ *app, d *Draft, _ []forgeapi.Option) {
			d.Connection = forgeapi.Connection{WebBaseURL: "https://ghe.example", Family: forgeapi.FamilyGitHub}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, w, store := inBubble(t, codesOf(dotCom+"/login/device", 5, 900), tokenPoll)
				d := deviceDraft("forge")
				dev := mustStart(t, c, person, d)
				time.Sleep(6 * time.Second)
				d.Credential.Device = dev.Handle
				test.mod(t, store, d, w.options())
				if _, err := c.Check(t.Context(), person, d); !errors.Is(err, ErrConnectionChanged) {
					t.Errorf("Check = %v; want ErrConnectionChanged", err)
				}
				got, _ := c.ReadDevice(person, dev.Handle)
				if got.State != DeviceEnded || !errors.Is(got.Err, ErrConnectionChanged) {
					t.Errorf("ReadDevice = %v %v; want ended, ErrConnectionChanged", got.State, got.Err)
				}
			})
		})
	}
}

func TestAServerFailureKeepsThePollerPolling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, w, _ := inBubble(t, codesOf(dotCom+"/login/device", 5, 900), serverFailure, tokenPoll)
		dev := mustStart(t, c, person, deviceDraft("forge"))
		time.Sleep(time.Minute)
		if got, _ := c.ReadDevice(person, dev.Handle); got.State != DeviceGranted || w.count("poll") != 2 {
			t.Errorf("after a 503 then a token: %v with %d polls; want granted after 2", got.State, w.count("poll"))
		}
	})
}

func TestStartDeviceCountsTheStartsInFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, w, _ := inBubble(t, codesOf(dotCom+"/login/device", 5, 60))
		w.hold, w.entered = make(chan struct{}), make(chan struct{}, devicesPerProcess)
		var starts sync.WaitGroup
		for p := range devicesPerProcess / devicesPerPrincipal {
			for range devicesPerPrincipal {
				starts.Go(func() {
					caller := Caller{Principal: "p" + strconv.Itoa(p), Session: "s"}
					if _, err := c.StartDevice(t.Context(), caller, deviceDraft("forge"), deviceRequest); err != nil {
						t.Errorf("StartDevice = %v", err)
					}
				})
			}
		}
		for range devicesPerProcess {
			<-w.entered
		}
		if _, err := c.StartDevice(t.Context(), Caller{Principal: "late", Session: "s"}, deviceDraft("forge"), deviceRequest); !errors.Is(err, ErrDeviceBusy) {
			t.Errorf("a start beside 256 in flight = %v; want ErrDeviceBusy", err)
		}
		close(w.hold)
		starts.Wait()
		time.Sleep(time.Minute + deviceSweepGrace)
	})
}

func TestASaveThroughTheConnectorEndsTheKeysSignIns(t *testing.T) {
	store := testStore(t)
	a := newApproved(t, store, nil)
	pat := &Draft{Key: "forge", Connection: a.d.Connection, Credential: Credential{Token: masked.NewSecret("ghp_one")}}
	mustSave(t, a.c, store, pat, mustCheck(t, a.c, person, pat).Ticket, "x")
	if got := readState(t, a); got.State != DeviceEnded || !errors.Is(got.Err, ErrConnectionChanged) {
		t.Errorf("the granted sign-in after another save of its key reads %v %v; want ended, ErrConnectionChanged", got.State, got.Err)
	}
}

func TestATicketNamesItsSignIn(t *testing.T) {
	store := testStore(t)
	a := newApproved(t, store, nil)
	other := *a.d
	other.Credential.Device = a.approve(t, person, a.d)
	if _, err := a.c.Save(t.Context(), person, &other, a.ticket, store.save("x")); !errors.Is(err, ErrConnectionChanged) {
		t.Errorf("Save of a second sign-in with the first's ticket = %v; want ErrConnectionChanged", err)
	}
}

func TestADeviceDraftNamesNoOtherCredential(t *testing.T) {
	c := forgeConnector(t, testStore(t), nil)
	for _, test := range []struct {
		mod  func(*Draft)
		name string
	}{
		{name: "a token", mod: func(d *Draft) { d.Credential.Token = masked.NewSecret("ghp_one") }},
		{name: "an App key", mod: func(d *Draft) { d.Credential.App = &AppKey{PEM: appPEM(t), Issuer: "1"} }},
		{name: "a kept credential", mod: func(d *Draft) { d.Keep.Credential = true }},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := deviceDraft("forge")
			d.Credential.Device = handleID()
			test.mod(d)
			if _, err := c.Check(t.Context(), person, d); !errors.Is(err, ErrDraftInvalid) {
				t.Errorf("Check = %v; want ErrDraftInvalid", err)
			}
		})
	}
}

func TestCloseEndsEverySignInAndWaitsForItsPoller(t *testing.T) {
	t.Run("a poller waiting out its interval", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c, w, _ := inBubble(t, codesOf(dotCom+"/login/device", 5, 900))
			dev := mustStart(t, c, person, deviceDraft("forge"))
			start := time.Now()
			c.Close()
			if d := time.Since(start); d != 0 {
				t.Errorf("Close returned after %v; want at once", d)
			}
			time.Sleep(time.Minute)
			if n := w.count("poll"); n != 0 {
				t.Errorf("a closed sign-in sent %d polls; want 0", n)
			}
			if _, err := c.ReadDevice(person, dev.Handle); !errors.Is(err, ErrClosed) {
				t.Errorf("ReadDevice after Close = %v; want ErrClosed", err)
			}
		})
	})
	t.Run("a poller in a poll", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c, w, _ := inBubble(t, codesOf(dotCom+"/login/device", 5, 900))
			w.pollHold, w.entered = make(chan struct{}), make(chan struct{}, 1)
			mustStart(t, c, person, deviceDraft("forge"))
			<-w.entered
			closed := make(chan struct{})
			go func() {
				c.Close()
				close(closed)
			}()
			synctest.Wait()
			select {
			case <-closed:
				t.Fatal("Close returned while the poller's poll was in flight")
			default:
			}
			close(w.pollHold)
			<-closed
			if n := w.count("poll"); n != 1 {
				t.Errorf("the poller sent %d polls; want the 1 in flight at Close", n)
			}
		})
	})
	t.Run("a swept sign-in's poller in a poll", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newDeviceWire(codesOf(dotCom+"/login/device", 5, 60), tokenPoll)
			w.pollHold, w.entered = make(chan struct{}), make(chan struct{}, 1)
			c := deviceConnector(t, testStore(t), w, func(cfg *Config) {
				cfg.ClientOptions = append(cfg.ClientOptions, forgeapi.WithOperationTimeout(10*time.Minute))
			})
			dev := mustStart(t, c, person, deviceDraft("forge"))
			h := c.devices.held[dev.Handle]
			<-w.entered
			time.Sleep(time.Minute + deviceSweepGrace)
			if _, err := c.ReadDevice(person, dev.Handle); !errors.Is(err, ErrDeviceNotFound) {
				t.Fatalf("ReadDevice once swept = %v; want ErrDeviceNotFound", err)
			}
			close(w.pollHold)
			synctest.Wait()
			h.mu.Lock()
			state, token := h.state, h.rec.Token.Reveal()
			h.mu.Unlock()
			if state != handleEnded || token != "" {
				t.Errorf("the swept handle is %v holding %q; want it ended, holding no grant", state, token)
			}
			start := time.Now()
			c.Close()
			if d := time.Since(start); d != 0 {
				t.Errorf("Close returned after %v; want at once", d)
			}
		})
	})
	t.Run("a start in flight", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c, w, _ := inBubble(t, codesOf(dotCom+"/login/device", 5, 900))
			w.hold, w.entered = make(chan struct{}), make(chan struct{}, 1)
			started := make(chan error, 1)
			go func() {
				_, err := c.StartDevice(t.Context(), person, deviceDraft("forge"), deviceRequest)
				started <- err
			}()
			<-w.entered
			c.Close()
			close(w.hold)
			if err := <-started; !errors.Is(err, ErrClosed) {
				t.Errorf("a start answered after Close = %v; want ErrClosed", err)
			}
			time.Sleep(time.Minute)
			if n := w.count("poll"); n != 0 || len(c.devices.held) != 0 || len(c.devices.starting) != 0 {
				t.Errorf("after Close: %d polls, %d handles, %d reservations; want none", n, len(c.devices.held), len(c.devices.starting))
			}
		})
	})
}

// A connection that goes while the forge answers the start takes the sign-in along,
// which nobody could end before.
func TestAStartEndsWithTheConnectionItIsFor(t *testing.T) {
	for _, removed := range []bool{true, false} {
		a := testStore(t)
		w := newDeviceWire(codesOf(dotCom+"/login/device", 1, 900), pendingPoll)
		w.hold, w.entered = make(chan struct{}), make(chan struct{}, 1)
		c := deviceConnector(t, a, w, nil)
		started := make(chan error, 1)
		go func() {
			_, err := c.StartDevice(context.Background(), person, deviceDraft("forge"), deviceRequest)
			started <- err
		}()
		<-w.entered
		key := "other"
		if removed {
			key = "forge"
		}
		if _, err := c.Remove(t.Context(), person, key, Version{}, a.remove); err != nil {
			t.Fatalf("Remove = %v", err)
		}
		close(w.hold)
		if err := <-started; errors.Is(err, ErrConnectionChanged) != removed || !removed && err != nil {
			t.Errorf("StartDevice = %v; want it refused: %v", err, removed)
		}
		c.Close()
	}
}

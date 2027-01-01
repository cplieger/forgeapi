package forgewire

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

// The device sign-in's bounds: the handles one principal and the process
// hold at once, every state counted until the sweep drops it, and how long
// a handle stays answerable after its grant expired.
const (
	devicesPerPrincipal = 16
	devicesPerProcess   = 256
	deviceSweepGrace    = time.Minute
)

// The device sign-in's refusals.
var (
	// ErrDeviceNotFound is a handle this Connector does not hold for the
	// caller's principal and session: never started, cancelled, swept after
	// its grant expired, or another caller's.
	ErrDeviceNotFound = errors.New("forgewire: no device sign-in under that handle")
	// ErrDeviceBusy is a start over the device sign-ins one principal or the
	// process may hold; one ending and expiring, or a cancel, frees a place.
	ErrDeviceBusy = errors.New("forgewire: too many device sign-ins are in progress")
	// ErrDevicePending is a check or save of a sign-in the person has not
	// approved yet.
	ErrDevicePending = errors.New("forgewire: the device sign-in is not approved yet")
	// ErrGrantConsumed is a check or save of a sign-in an earlier save
	// consumed. It arrives inside a [forgeapi.Error] carrying
	// [forgeapi.CodeGrantConsumed].
	ErrGrantConsumed = errors.New("forgewire: the device sign-in was saved by an earlier request")
)

// DeviceState is how far a device sign-in got.
type DeviceState uint8

const (
	// DevicePolling waits for the person to approve the grant.
	DevicePolling DeviceState = iota + 1
	// DeviceGranted holds the granted credential for a check and a save.
	DeviceGranted
	// DeviceSaved is a sign-in whose save committed.
	DeviceSaved
	// DeviceEnded is a sign-in that can no longer be saved; Device.Err says
	// why.
	DeviceEnded
)

// Device is a device sign-in as the person is shown it. It carries neither
// the device code nor the granted token.
type Device struct {
	Expires time.Time
	// Err is why an ended sign-in ended.
	Err             error
	Handle          string
	UserCode        string
	VerificationURI string
	// VerificationURIComplete is the page with the user code filled in, ""
	// where the issuer sent none.
	VerificationURIComplete string
	// Version is the saved connection's, for DeviceSaved.
	Version  Version
	Interval time.Duration
	State    DeviceState
}

// handleState is a handle's state, held in this process alone.
type handleState uint8

const (
	handlePolling handleState = iota + 1
	handleGranted
	handleSaved
	handleEnded
)

// handle is one device sign-in, bound to who started it, the key, the
// destination and the row the key held then.
type handle struct {
	expires time.Time
	end     error
	grant   *creds.DeviceGrant
	halt    context.CancelFunc
	rec     creds.Record
	id      string
	// principal, session and key are who started the sign-in and for which
	// connection.
	principal string
	session   string
	key       string
	version   Version
	live      [32]byte
	// expected is the Binding of the row the key held at the start.
	expected int64
	family   forgeapi.Family
	state    handleState
	// saving is held for a whole save, so two saves of one handle run one
	// after the other and the second reads the first's outcome.
	saving chan struct{}
	mu     sync.Mutex
}

// devices is a Connector's device sign-ins.
type devices struct {
	held map[string]*handle
	// starting counts each principal's starts whose device-code request is
	// in flight.
	starting map[string]int
	// pollers counts the running pollers; admit adds each under mu while
	// closed is false, so close's Wait sees every one.
	pollers sync.WaitGroup
	mu      sync.Mutex
	closed  bool
}

// StartDevice starts a device sign-in for d's key and destination with the
// consumer's OAuth application req and answers what the person is shown; d
// carries no credential. A kept secret passes the gate and a retarget
// [Config].Authorize, as on [Connector.Check], nothing sent before them. One
// poller polls the grant until it ends; [Connector.ReadDevice] reads its
// state, and the handle stands in Credential.Device for the check and the
// save. A refusal is [ErrDraftInvalid], a store failure, the gate's,
// Authorize's, [ErrDeviceBusy], [ErrConnectionChanged] where the connection was
// removed meanwhile, or the base's of the connection or grant. It asks
// the forge for 45 seconds at most, and the poller goes on.
func (c *Connector) StartDevice(ctx context.Context, caller Caller, d *Draft, req creds.GrantRequest) (Device, error) {
	if err := c.open(); err != nil {
		return Device{}, err
	}
	if err := ctx.Err(); err != nil {
		return Device{}, err
	}
	if err := d.startable(); err != nil {
		return Device{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, c.within)
	defer cancel()
	t, err := targetOf(d.Connection, c.options(d.Reach))
	if err != nil {
		return Device{}, err
	}
	removals := c.removed.last()
	e, err := c.load(ctx, opStartDevice, d.Key, t.family)
	if err != nil {
		c.report(err)
		return Device{}, err
	}
	err = c.retargetGate(ctx, &caller, d, &t, &e)
	if err != nil {
		return Device{}, err
	}
	err = c.devices.reserve(caller.Principal, c.now())
	if err != nil {
		return Device{}, err
	}
	g, err := creds.StartDeviceGrant(ctx, d.Connection, t.family, req, c.options(d.Reach)...)
	if err != nil {
		c.devices.admit(caller.Principal, nil)
		return Device{}, err
	}
	pctx, halt := context.WithCancel(context.WithoutCancel(ctx))
	h := &handle{
		id: handleID(), principal: caller.Principal, session: caller.Session, key: d.Key,
		live: t.live, expected: bindingOf(&e), expires: g.Expires(), family: t.family,
		grant: g, halt: halt, state: handlePolling, saving: make(chan struct{}, 1),
	}
	if !c.devices.admit(caller.Principal, h) {
		halt()
		g.Close()
		return Device{}, ErrClosed
	}
	go func() {
		defer c.devices.pollers.Done()
		h.poll(pctx)
	}()
	if h.expected == 0 && c.removed.since(d.Key, removals) {
		// The connection went while the forge answered, when nobody knew of h.
		h.mu.Lock()
		h.endLocked(ErrConnectionChanged)
		h.mu.Unlock()
		return Device{}, ErrConnectionChanged
	}
	return h.view(), nil
}

// ReadDevice answers the state of caller's sign-in id, sending nothing.
func (c *Connector) ReadDevice(caller Caller, id string) (Device, error) {
	h, err := c.devices.lookup(&caller, id, c.now())
	if err != nil {
		return Device{}, err
	}
	return h.view(), nil
}

// CancelDevice ends caller's sign-in id whatever its state and frees its
// place at once; a grant approved after it is handed to nobody.
func (c *Connector) CancelDevice(caller Caller, id string) error {
	h, err := c.devices.lookup(&caller, id, c.now())
	if err != nil {
		return err
	}
	c.devices.drop(h)
	h.mu.Lock()
	h.endLocked(ErrDeviceNotFound)
	h.mu.Unlock()
	return nil
}

// startable refuses a draft a device sign-in cannot start from: no key,
// a connection or draft naming its own credential, or a kept credential.
func (d *Draft) startable() error {
	switch {
	case d.Key == "":
		return fmt.Errorf("%w: no key", ErrDraftInvalid)
	case d.Connection.Credential != nil || d.Connection.Anonymous:
		return fmt.Errorf("%w: the connection names its own credential", ErrDraftInvalid)
	case !d.Credential.Token.IsZero() || d.Credential.App != nil || d.Credential.Device != "" || d.Keep.Credential:
		return fmt.Errorf("%w: a device sign-in supplies the credential", ErrDraftInvalid)
	}
	return nil
}

// handleID is 32 random bytes in unpadded base64url.
func handleID() string {
	var raw [32]byte
	_, _ = rand.Read(raw[:]) // crypto/rand.Read never answers an error
	return base64.RawURLEncoding.EncodeToString(raw[:])
}

// devicePrint is the HMAC under the Connector's key of a handle's id, the
// ticket's credential print for a granted credential.
func (c *Connector) devicePrint(id string) [32]byte {
	h := hmac.New(sha256.New, c.k[:])
	writeField(h, "device")
	writeField(h, id)
	return [32]byte(h.Sum(nil))
}

// poll polls h's grant until it is approved or ends, or ctx ends. A grant
// approved after h ended is dropped.
func (h *handle) poll(ctx context.Context) {
	defer h.halt()
	defer h.grant.Close()
	for {
		rec, won, err := h.grant.Poll(ctx)
		if err == nil && !won {
			continue
		}
		if fe, ok := errors.AsType[*forgeapi.Error](err); ok && fe.Retryable {
			continue
		}
		h.mu.Lock()
		switch {
		case h.state != handlePolling:
		case won:
			h.state, h.rec = handleGranted, rec
		default:
			h.endLocked(err)
		}
		h.mu.Unlock()
		return
	}
}

// view answers h as the person is shown it.
func (h *handle) view() Device {
	h.mu.Lock()
	defer h.mu.Unlock()
	d := Device{
		Handle: h.id, Expires: h.expires, UserCode: h.grant.UserCode(), VerificationURI: h.grant.VerificationURI(),
		VerificationURIComplete: h.grant.VerificationURIComplete(), Interval: h.grant.Interval(),
	}
	switch h.state {
	case handlePolling:
		d.State = DevicePolling
	case handleGranted:
		d.State = DeviceGranted
	case handleSaved:
		d.State, d.Version = DeviceSaved, h.version
	case handleEnded:
		d.State, d.Err = DeviceEnded, h.end
	}
	return d
}

// endLocked ends h with err, dropping any granted record, and stops its
// poller in the same hold of mu, so no poll answered later moves h.
func (h *handle) endLocked(err error) {
	h.state, h.end, h.rec = handleEnded, err, creds.Record{}
	h.halt()
}

// refusal answers why h can neither be checked nor saved yet or any more, nil
// for a granted or saved one.
func (h *handle) refusal() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.refusalLocked()
}

func (h *handle) refusalLocked() error {
	switch h.state {
	case handlePolling:
		return ErrDevicePending
	case handleEnded:
		return h.end
	case handleGranted, handleSaved:
	}
	return nil
}

// granted answers the record h holds for a check or save of d by cand,
// where h is granted for d's key, destination and the row e: a pending,
// consumed or ended handle answers its state's refusal, and a draft or
// row other than the one the sign-in started for ends it with
// [ErrConnectionChanged].
func (h *handle) granted(op string, d *Draft, cand *candidate, e *creds.Entry) (creds.Record, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.refusalLocked(); err != nil {
		return creds.Record{}, err
	}
	switch {
	case h.state == handleSaved:
		return creds.Record{}, grantConsumed(op, h.family)
	case h.key != d.Key || h.live != cand.target.live || bindingOf(e) != h.expected:
		h.endLocked(ErrConnectionChanged)
		return creds.Record{}, ErrConnectionChanged
	}
	return h.rec, nil
}

// grantedFor reads the granted record of d's handle for caller into cand,
// answering the refusal [handle.granted] answers.
func (c *Connector) grantedFor(op string, caller *Caller, d *Draft, cand *candidate, e *creds.Entry) error {
	h, err := c.devices.lookup(caller, d.Credential.Device, c.now())
	if err != nil {
		return err
	}
	rec, err := h.granted(op, d, cand, e)
	if err != nil {
		return err
	}
	cand.granted = &rec
	return nil
}

// grantConsumed answers [ErrGrantConsumed] inside
// [forgeapi.CodeGrantConsumed].
func grantConsumed(op string, family forgeapi.Family) error {
	return &forgeapi.Error{
		Op: op, Code: forgeapi.CodeGrantConsumed, Family: family, Kind: forgeapi.KindConflict,
		Message: "the device sign-in was saved by an earlier request", Refusal: ErrGrantConsumed,
	}
}

// reserve holds a place for a start by principal, refusing [ErrClosed]
// after close and [ErrDeviceBusy] where the principal or the process holds
// its bound, every handle counted; admit releases it.
func (ds *devices) reserve(principal string, now time.Time) error {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	if ds.closed {
		return ErrClosed
	}
	ds.sweepLocked(now)
	all, mine := len(ds.held), ds.starting[principal]
	for _, h := range ds.held {
		if h.principal == principal {
			mine++
		}
	}
	for _, n := range ds.starting {
		all += n
	}
	if all >= devicesPerProcess || mine >= devicesPerPrincipal {
		return ErrDeviceBusy
	}
	if ds.starting == nil {
		ds.starting = map[string]int{}
	}
	ds.starting[principal]++
	return nil
}

// admit releases principal's reserved place, holding h in it and counting
// its poller where h is not nil, false where close ran since the reserve.
func (ds *devices) admit(principal string, h *handle) bool {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	ds.starting[principal]--
	if ds.starting[principal] == 0 {
		delete(ds.starting, principal)
	}
	if h == nil || ds.closed {
		return false
	}
	if ds.held == nil {
		ds.held = map[string]*handle{}
	}
	ds.held[h.id] = h
	ds.pollers.Add(1)
	return true
}

// close marks ds closed and answers the handles it held, nil where it was
// closed already.
func (ds *devices) close() []*handle {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	if ds.closed {
		return nil
	}
	ds.closed = true
	hs := slices.Collect(maps.Values(ds.held))
	ds.held = nil
	return hs
}

// lookup answers caller's handle id, [ErrClosed] after close and
// [ErrDeviceNotFound] for one it does not hold or another principal's or
// session's.
func (ds *devices) lookup(caller *Caller, id string, now time.Time) (*handle, error) {
	ds.mu.Lock()
	closed := ds.closed
	ds.sweepLocked(now)
	h := ds.held[id]
	ds.mu.Unlock()
	if closed {
		return nil, ErrClosed
	}
	if h == nil || h.principal != caller.Principal || h.session != caller.Session {
		return nil, ErrDeviceNotFound
	}
	return h, nil
}

func (ds *devices) drop(h *handle) {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	delete(ds.held, h.id)
}

// endKey ends every pending or granted handle for key, since a new credential
// or a removal moved the row they started from.
func (ds *devices) endKey(key string) {
	ds.mu.Lock()
	var hs []*handle
	for _, h := range ds.held {
		if h.key == key {
			hs = append(hs, h)
		}
	}
	ds.mu.Unlock()
	for _, h := range hs {
		h.mu.Lock()
		if h.state == handlePolling || h.state == handleGranted {
			h.endLocked(ErrConnectionChanged)
		}
		h.mu.Unlock()
	}
}

// sweepLocked ends and drops every handle whose grant expired a grace ago,
// whatever its state, so a poll still in flight is cancelled and a grant it
// wins is handed to nobody.
func (ds *devices) sweepLocked(now time.Time) {
	for id, h := range ds.held {
		if !now.Before(h.expires.Add(deviceSweepGrace)) {
			h.mu.Lock()
			h.endLocked(ErrDeviceNotFound)
			h.mu.Unlock()
			delete(ds.held, id)
		}
	}
}

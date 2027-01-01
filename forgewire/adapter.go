package forgewire

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"slices"

	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/httpwire"
)

// The rows [Adapter] answers, by name, for an AdapterUse's Mount and Skip.
const (
	RowDetect       = "forge.detect"
	RowTest         = "forge.test"
	RowConnect      = "forge.connect"
	RowDelete       = "forge.delete"
	RowDeviceBegin  = "forge.device.begin"
	RowDeviceRead   = "forge.device.read"
	RowDeviceCancel = "forge.device.cancel"
)

// adapterName is the adapter's name in a table, each row's provenance.
const adapterName = "forgewire"

// draftBody is the body cap of a row carrying a draft: the 64 KiB a consumer's
// settings may take, beside the connection's certificates and keys.
const draftBody = 256 << 10

// Rows is what forgewire's HTTP rows need beside the [Connector]. D is the
// consumer's own wire type for a connection: its address, the secrets it
// keeps or supplies and its settings, as the consumer's settings hold them.
type Rows[D any] struct {
	// Caller answers who sends the request, from the principal the
	// consumer's guard admitted. forgewire sets Retarget itself.
	Caller func(ctx context.Context) (Caller, error)
	// Draft answers the draft d stands for under key ("" on forge.detect),
	// with its Connection, Reach and Keep set and every kept secret filled
	// in from the saved connection. forgewire sets the draft's key, token,
	// App, device sign-in and probe from the request. A [RefusedError] answers
	// connection_refused, an error wrapping [ErrDraftInvalid]
	// connection_invalid, an *httpwire.Error of a code the row lists itself,
	// and any other error internal_error.
	Draft func(ctx context.Context, key string, d *D) (*Draft, error)
	// Save saves a checked connection and d, the consumer's own data of it, in
	// one transaction, and Remove removes both; see [Saving] and [Removing].
	Save   func(ctx context.Context, s *Saving, d *D) error
	Remove func(ctx context.Context, r *Removing) error
	// MayRetarget refuses who may not send a saved secret to a new destination,
	// in an *httpwire.Error: whoever can, can read the secret there. Admit an
	// owner of the app alone. It is asked after the person has proved that they
	// are there, and before anything is sent.
	MayRetarget func(ctx context.Context) error
	// DraftCodes are the codes of the consumer's own that Draft and MayRetarget
	// answer in an *httpwire.Error, on every row that has a draft: such as a
	// right that only the draft shows to be needed.
	DraftCodes []errcode.Code
	// SaveCodes and RemoveCodes are the codes of the consumer's own catalog
	// that Save and Remove answer in an *httpwire.Error, such as a name that
	// is taken. A code not listed answers internal_error.
	SaveCodes, RemoveCodes []errcode.Code
	// Grant answers the OAuth application, or the GitHub App, that a device
	// sign-in of d under key asks for. Without it, or where it answers no
	// ClientID, forge.device.begin answers forge_device_unsupported.
	Grant func(ctx context.Context, key string, d *D) (creds.GrantRequest, error)
	// Access admits forge.detect, forge.test and the device rows, and
	// Change admits forge.connect and forge.delete, the two that change a
	// stored credential. A check or device start sending a kept secret to a
	// new destination also needs [Config].Authorize.
	Access, Change httpwire.Access
}

// Adapter answers forgewire's rows over c as one httpwire adapter, with their
// bindings, codes and forgewire's owner; a table lists it in one AdapterUse
// naming each row in Mount or Skip. It refuses a nil Connector, Caller,
// Draft, Save, Remove or MayRetarget with [ErrConfigInvalid], and an Access that differs
// from Change without a [Config].Authorize, since a check may send a kept
// secret to a new destination.
func Adapter[D any](c *Connector, rows Rows[D]) (*httpwire.Adapter, error) {
	if c == nil || rows.Caller == nil || rows.Draft == nil || rows.Save == nil || rows.Remove == nil || rows.MayRetarget == nil {
		return nil, errors.Join(ErrConfigInvalid, errors.New("forgewire: Adapter needs a Connector, Caller, Draft, Save, Remove and MayRetarget"))
	}
	if c.cfg.Authorize == nil && !reflect.DeepEqual(rows.Access, rows.Change) {
		return nil, errors.Join(ErrConfigInvalid, errors.New("forgewire: rows with an Access of their own need Config.Authorize"))
	}
	h := &handlers[D]{c: c, rows: rows}
	return &httpwire.Adapter{
		Name:   adapterName,
		Specs:  specs(),
		Owners: []*httpwire.Owner{owner()},
		Areas: []httpwire.Area{{
			Name:        "forge",
			Description: "Connects a forge account: detects the forge, runs a device sign-in, checks what a credential can do, and saves or removes the connection.",
		}},
		Endpoints: endpoints[D](&rows),
		Bindings: []httpwire.Binding{
			httpwire.Bind(RowDetect, h.detect), httpwire.Bind(RowTest, h.check),
			httpwire.Bind(RowConnect, h.save), httpwire.Bind(RowDelete, h.remove),
			httpwire.Bind(RowDeviceBegin, h.start), httpwire.Bind(RowDeviceRead, h.read),
			httpwire.Bind(RowDeviceCancel, h.cancel),
		},
	}, nil
}

// The codes each row answers itself or through forgewire's owner.
var (
	forgeCodes = []errcode.Code{codeUnreachable, codeRateLimited, codeRefused, codeInvalid, codeUnknownProduct, codeRefusedByApp}
	draftCodes = append(append([]errcode.Code{}, forgeCodes...),
		codeTokenInvalid, codeAppKeyInvalid, codeChanged, codeReconnect, httpwire.CodeNotFound, codeDevicePending,
		codeConsumed, codeDeviceExpired, codeDeviceDenied, httpwire.CodeStoreUnavailable, codeStoreFailed, codeForbidden, codeAccountChanged)
	saveCodes  = append(append([]errcode.Code{}, draftCodes...), codeCaps, httpwire.CodeOutcomeUnknown)
	startCodes = append(append([]errcode.Code{}, forgeCodes...),
		codeDeviceBusy, codeDeviceUnsupported, codeChanged, codeReconnect, httpwire.CodeStoreUnavailable, codeStoreFailed, codeForbidden)
	removeCodes = []errcode.Code{codeChanged, codeInvalid, httpwire.CodeOutcomeUnknown, httpwire.CodeStoreUnavailable, codeStoreFailed, codeForbidden, codeRefusedByApp}
)

// reasonCodes are the codes wireError answers with the base's code as
// their reason, connection_invalid's own "draft" and the consumer's own.
var reasonCodes = []errcode.Code{
	codeUnreachable, codeRateLimited, codeRefused, codeInvalid, codeUnknownProduct, codeTokenInvalid,
	codeAppKeyInvalid, codeReconnect, codeDeviceExpired, codeDeviceDenied, codeDeviceUnsupported, codeRefusedByApp,
}

func endpoints[D any](rows *Rows[D]) []httpwire.Endpoint {
	// reasons marks each of codes that carries the base's code as its
	// reason, which no closed list can name.
	reasons := func(codes []errcode.Code) map[errcode.Code]httpwire.ReasonSet {
		m := map[errcode.Code]httpwire.ReasonSet{}
		for _, c := range codes {
			if slices.Contains(reasonCodes, c) {
				m[c] = httpwire.ReasonSet{Open: true}
			}
		}
		return m
	}
	retarget := []string{actionRetarget}
	return []httpwire.Endpoint{
		{
			Name: RowDetect, Method: http.MethodPost, Path: "/forges/detect", Access: rows.Access, Adapter: adapterName,
			Summary:     "Detect a forge",
			Description: "Reads, anonymously, which forge the connection's web base names, and answers its family, product, version and bases. A connection carrying a header, client certificate or proxy login is refused connection_invalid with nothing sent: test it instead.",
			Request:     reflect.TypeFor[DetectRequest[D]](), Response: reflect.TypeFor[DetectResult](),
			Codes: slices.Concat(forgeCodes, rows.DraftCodes), Reasons: reasons(forgeCodes), MaxBody: draftBody,
		},
		{
			Name: RowTest, Method: http.MethodPost, Path: "/forges/test", Access: rows.Access, Adapter: adapterName,
			Summary:     "Test a connection",
			Description: "Reads what the draft's credential can do at its destination: the account and its owners, every grant key's verdict, the probe's reach and permissions and the consumer's own checks, with the test_ticket forge.connect takes back. A draft keeping a saved secret at another destination is the person action secret_retarget.",
			Request:     reflect.TypeFor[DraftRequest[D]](), Response: reflect.TypeFor[TestResult](),
			Codes: slices.Concat(draftCodes, rows.DraftCodes), Reasons: reasons(draftCodes), MaxBody: draftBody, PersonActions: retarget,
		},
		{
			Name: RowConnect, Method: http.MethodPost, Path: "/forges/connect", Access: rows.Change, Adapter: adapterName,
			Summary:     "Save a tested connection",
			Description: "Checks the draft again and saves it with the app's own data where the key still holds the credential forge.test saw, answering the saved connection's version. The test_ticket is the precondition: a credential changed since the test answers connection_changed with nothing sent or written, and a save whose answer was lost answers the same version when sent again.",
			Request:     reflect.TypeFor[SaveRequest[D]](), Response: reflect.TypeFor[SaveResult](),
			Codes: slices.Concat(saveCodes, rows.DraftCodes, rows.SaveCodes), Reasons: reasons(saveCodes), MaxBody: draftBody, PersonActions: retarget,
		},
		{
			Name: RowDelete, Method: http.MethodDelete, Path: "/forges/{key}", Access: rows.Change, Adapter: adapterName,
			Summary:     "Remove a connection",
			Description: "Removes the connection where it is still at the version the person confirmed, then asks the forge, once and where it can end a token at all, to end one that a sign-in brought. A token that a person made stays, since other programs may use it, unless end_token is true. revoked says whether the token is ended: the forge ended it, or said that it was no longer valid. A version the key no longer holds answers connection_changed with nothing removed, and a removal already done answers success.",
			Params:      reflect.TypeFor[KeyParams](), Query: reflect.TypeFor[RemoveQuery](), Response: reflect.TypeFor[RemoveResult](),
			Codes: slices.Concat(removeCodes, rows.RemoveCodes), Reasons: reasons(removeCodes),
		},
		{
			Name: RowDeviceBegin, Method: http.MethodPost, Path: "/forges/devices/begin", Access: rows.Access, Adapter: adapterName,
			Summary:     "Start a device sign-in",
			Description: "Starts an OAuth device sign-in for the draft's key and destination and answers its handle, the user code and the page the person approves it on. The server polls the forge; forge.device.read reads how far it got, and forge.test and forge.connect take the handle as the draft's device.",
			Request:     reflect.TypeFor[StartRequest[D]](), Response: reflect.TypeFor[DeviceResult](),
			Codes: slices.Concat(startCodes, rows.DraftCodes), Reasons: reasons(startCodes), MaxBody: draftBody, PersonActions: retarget,
		},
		{
			Name: RowDeviceRead, Method: http.MethodGet, Path: "/forges/devices/{handle}/read", Access: rows.Access, Adapter: adapterName,
			Summary:     "Read a device sign-in",
			Description: "Answers how far the caller's device sign-in got, sending nothing to the forge. A handle another caller started, or one that ended and was swept, answers not_found.",
			Params:      reflect.TypeFor[HandleParams](), Response: reflect.TypeFor[DeviceResult](),
			Codes: []errcode.Code{httpwire.CodeNotFound},
		},
		{
			Name: RowDeviceCancel, Method: http.MethodPost, Path: "/forges/devices/{handle}/cancel", Access: rows.Access, Adapter: adapterName,
			Summary:     "Cancel a device sign-in",
			Description: "Ends the caller's device sign-in whatever its state and frees its place at once, sending nothing to the forge; a grant the person approves after it is handed to nobody. A handle another caller started, one already cancelled, or one that ended and was swept answers not_found.",
			Params:      reflect.TypeFor[HandleParams](),
			Codes:       []errcode.Code{httpwire.CodeNotFound},
		},
	}
}

type handlers[D any] struct {
	c    *Connector
	rows Rows[D]
}

type (
	noneP = httpwire.None
	noneQ = httpwire.None
	noneB = httpwire.None
	noneH = httpwire.None
)

func (h *handlers[D]) detect(ctx context.Context, call httpwire.Call[noneP, noneQ, DetectRequest[D], noneH]) (DetectResult, error) {
	d, err := h.consumerDraft(ctx, "", &call.Body.Connection)
	if err != nil {
		return DetectResult{}, err
	}
	got, err := h.c.Detect(ctx, d.Connection, d.Reach)
	if err != nil {
		return DetectResult{}, wireError(err)
	}
	return DetectResult{
		WebBaseURL: got.WebBaseURL, APIBaseURL: got.APIBaseURL, Version: got.Version,
		Family: enumOf[Family](got.Family.String()), Product: enumOf[Product](got.Product.String()),
	}, nil
}

func (h *handlers[D]) check(ctx context.Context, call httpwire.Call[noneP, noneQ, DraftRequest[D], noneH]) (TestResult, error) {
	b := &call.Body
	d, err := h.draft(ctx, b.Key, &b.Connection, supplied{token: b.Token, app: b.App, device: b.Device}, b.Probe)
	if err != nil {
		return TestResult{}, err
	}
	var ck Checked
	err = h.asPerson(ctx, func(caller Caller) (err error) {
		ck, err = h.c.Check(ctx, caller, d)
		return err
	})
	if err != nil {
		return TestResult{}, err
	}
	return ck.Result(), nil
}

func (h *handlers[D]) save(ctx context.Context, call httpwire.Call[noneP, noneQ, SaveRequest[D], noneH]) (SaveResult, error) {
	b := &call.Body
	d, err := h.draft(ctx, b.Key, &b.Connection, supplied{token: b.Token, app: b.App, device: b.Device}, b.Probe)
	if err != nil {
		return SaveResult{}, err
	}
	var v Version
	err = h.asPerson(ctx, func(caller Caller) (err error) {
		v, err = h.c.Save(ctx, caller, d, string(b.Ticket), func(ctx context.Context, s *Saving) error {
			return h.rows.Save(ctx, s, &b.Connection)
		})
		return err
	})
	if err != nil {
		return SaveResult{}, err
	}
	return SaveResult{Version: v}, nil
}

func (h *handlers[D]) remove(ctx context.Context, call httpwire.Call[KeyParams, RemoveQuery, noneB, noneH]) (RemoveResult, error) {
	caller, err := h.caller(ctx)
	if err != nil {
		return RemoveResult{}, err
	}
	removed, err := h.c.Remove(ctx, caller, string(call.Params.Key), call.Query.Version, func(ctx context.Context, r *Removing) error {
		r.EndToken = call.Query.EndToken
		return h.rows.Remove(ctx, r)
	})
	if err != nil {
		return RemoveResult{}, wireError(err)
	}
	return RemoveResult(removed), nil
}

func (h *handlers[D]) start(ctx context.Context, call httpwire.Call[noneP, noneQ, StartRequest[D], noneH]) (DeviceResult, error) {
	if h.rows.Grant == nil {
		return DeviceResult{}, &httpwire.Error{Code: codeDeviceUnsupported, Message: messages[codeDeviceUnsupported]}
	}
	d, err := h.draft(ctx, call.Body.Key, &call.Body.Connection, supplied{}, nil)
	if err != nil {
		return DeviceResult{}, err
	}
	req, err := h.rows.Grant(ctx, d.Key, &call.Body.Connection)
	if err != nil {
		return DeviceResult{}, err
	}
	if req.ClientID == "" {
		return DeviceResult{}, &httpwire.Error{Code: codeDeviceUnsupported, Message: messages[codeDeviceUnsupported]}
	}
	var dev Device
	err = h.asPerson(ctx, func(caller Caller) (err error) {
		dev, err = h.c.StartDevice(ctx, caller, d, req)
		return err
	})
	if err != nil {
		return DeviceResult{}, err
	}
	return deviceResult(&dev), nil
}

func (h *handlers[D]) read(ctx context.Context, call httpwire.Call[HandleParams, noneQ, noneB, noneH]) (DeviceResult, error) {
	caller, err := h.caller(ctx)
	if err != nil {
		return DeviceResult{}, err
	}
	dev, err := h.c.ReadDevice(caller, string(call.Params.Handle))
	if err != nil {
		return DeviceResult{}, err
	}
	return deviceResult(&dev), nil
}

func (h *handlers[D]) cancel(ctx context.Context, call httpwire.Call[HandleParams, noneQ, noneB, noneH]) (httpwire.None, error) {
	caller, err := h.caller(ctx)
	if err != nil {
		return httpwire.None{}, err
	}
	return httpwire.None{}, h.c.CancelDevice(caller, string(call.Params.Handle))
}

// caller answers the consumer's Caller, Retarget unset.
func (h *handlers[D]) caller(ctx context.Context) (Caller, error) {
	caller, err := h.rows.Caller(ctx)
	caller.Retarget = false
	return caller, err
}

// consumerDraft answers Rows.Draft's draft under key, refusing none.
func (h *handlers[D]) consumerDraft(ctx context.Context, key string, conn *D) (*Draft, error) {
	d, err := h.rows.Draft(ctx, key, conn)
	switch {
	case err != nil:
		return nil, err
	case d == nil:
		return nil, errors.Join(ErrDraftInvalid, errors.New("forgewire: Draft answered no draft"))
	}
	return d, nil
}

// supplied is the credential a request carries, each nil where it carries
// none.
type supplied struct {
	token  *Token
	app    *AppRequest
	device *Handle
}

// draft answers the consumer's draft under key with the request's own
// credential and probe set.
func (h *handlers[D]) draft(ctx context.Context, key Key, conn *D, from supplied, probe *ProbeRequest) (*Draft, error) {
	d, err := h.consumerDraft(ctx, string(key), conn)
	if err != nil {
		return nil, err
	}
	d.Key, d.OtherAccount = string(key), false
	d.Credential = Credential{}
	if from.token != nil {
		d.Credential.Token = from.token.Secret.Secret
	}
	if from.app != nil {
		d.Credential.App = &AppKey{Issuer: string(from.app.Issuer), PEM: from.app.PrivateKey.Secret.Secret}
	}
	if from.device != nil {
		d.Credential.Device = string(*from.device)
	}
	d.Probe = nil
	if probe != nil {
		d.Probe = &Probe{Owner: string(probe.Owner)}
		for _, n := range probe.Needs {
			d.Probe.Needs = append(d.Probe.Needs, string(n))
		}
	}
	return d, nil
}

// asPerson runs fn as the caller, and once more with Retarget set where it
// refused a kept secret's new destination and the person may authorise
// that: a key is refused person_required, a session past its step-up
// window the guard's step-up code, and anybody else MayRetarget's. fn's gate refuses before anything is
// sent or written, so the first run left nothing to undo.
func (h *handlers[D]) asPerson(ctx context.Context, fn func(Caller) error) error {
	caller, err := h.caller(ctx)
	if err != nil {
		return err
	}
	err = fn(caller)
	if !errors.Is(err, ErrSecretRetarget) {
		return wireError(err)
	}
	if err := httpwire.RequirePerson(ctx, actionRetarget); err != nil {
		return err
	}
	if err := h.rows.MayRetarget(ctx); err != nil {
		return wireError(err)
	}
	caller.Retarget = true
	return wireError(fn(caller))
}

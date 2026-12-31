package forgewire

import (
	"cmp"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/httpwire"
)

// The codes forgewire's rows answer beside httpwire's built-in ones.
const (
	codeChanged           errcode.Code = "connection_changed"
	codeInvalid           errcode.Code = "connection_invalid"
	codeReconnect         errcode.Code = "reconnect_required"
	codeStoreFailed       errcode.Code = "store_failed"
	codeConsumed          errcode.Code = "grant_consumed"
	codeDevicePending     errcode.Code = "forge_device_pending"
	codeDeviceBusy        errcode.Code = "forge_device_busy"
	codeDeviceUnsupported errcode.Code = "forge_device_unsupported"
	codeDeviceExpired     errcode.Code = "forge_device_expired"
	codeDeviceDenied      errcode.Code = "forge_device_denied"
	codeCaps              errcode.Code = "forge_caps_insufficient"
	codeTokenInvalid      errcode.Code = "forge_token_invalid"
	codeAppKeyInvalid     errcode.Code = "forge_app_key_invalid"
	codeUnknownProduct    errcode.Code = "forge_unknown_product"
	codeUnreachable       errcode.Code = "forge_unreachable"
	codeRateLimited       errcode.Code = "forge_rate_limited"
	codeRefused           errcode.Code = "forge_refused"
	codeForbidden         errcode.Code = "connection_forbidden"
	codeAccountChanged    errcode.Code = "connection_account_changed"
	codeRefusedByApp      errcode.Code = "connection_refused"

	actionRetarget = "secret_retarget"
	reasonDraft    = "draft"
	// deviceBusyRetry is forge_device_busy's wait: a place frees when a
	// sign-in is cancelled or a minute after its code expires, and the first
	// is no time an answer can name.
	deviceBusyRetry = time.Minute
)

// CapsDetail is forge_caps_insufficient's detail: the grant keys the forge
// reads the credential as lacking.
type CapsDetail struct {
	Missing []string `json:"missing"`
}

// AccountDetail is connection_account_changed's detail: the login the saved
// connection acts as, and the one the new credential does.
type AccountDetail struct {
	Saved string `json:"saved"`
	Found string `json:"found"`
}

// specs are forgewire's codes as the catalog takes them.
func specs() map[errcode.Code]httpwire.Spec {
	return map[errcode.Code]httpwire.Spec{
		codeChanged:           {Status: http.StatusConflict, Remediation: "Read the connection again, check it, then save or remove it.", NoEffect: true},
		codeInvalid:           {Status: http.StatusUnprocessableEntity, Remediation: "Fix the connection the reason names, then check it again.", NoEffect: true},
		codeReconnect:         {Status: http.StatusConflict, Remediation: "Connect the forge account again: its saved credential can no longer be used.", NoEffect: true},
		codeStoreFailed:       {Status: http.StatusServiceUnavailable, Remediation: "Nothing was written: the app is stopping or its store failed; send the request again once it runs.", NoEffect: true},
		codeConsumed:          {Status: http.StatusConflict, Remediation: "Read the connection: an earlier request saved this sign-in.", NoEffect: true},
		codeDevicePending:     {Status: http.StatusConflict, Remediation: "Approve the sign-in on the forge, then send the request again.", NoEffect: true},
		codeDeviceBusy:        {Status: http.StatusTooManyRequests, Remediation: "Cancel a sign-in you no longer need, or start again after the Retry-After delay.", NoEffect: true, RetryAfter: deviceBusyRetry},
		codeDeviceUnsupported: {Status: http.StatusBadRequest, Remediation: "Connect this forge with a token: it offers no device sign-in here.", NoEffect: true},
		codeDeviceExpired:     {Status: http.StatusGone, Remediation: "Start the sign-in again.", NoEffect: true},
		codeDeviceDenied:      {Status: http.StatusConflict, Remediation: "Start the sign-in again and approve it on the forge.", NoEffect: true},
		codeCaps:              {Status: http.StatusUnprocessableEntity, Remediation: "Use a credential that holds the grants the detail names.", NoEffect: true, Detail: reflect.TypeFor[CapsDetail]()},
		codeTokenInvalid:      {Status: http.StatusBadRequest, Remediation: "Use a token the forge accepts: this one was refused as not signed in.", NoEffect: true},
		codeAppKeyInvalid:     {Status: http.StatusBadRequest, Remediation: "Fix the App key or its App id, then check it again.", NoEffect: true},
		codeUnknownProduct:    {Status: http.StatusBadRequest, Remediation: "Check the address: it names no forge this app can connect.", NoEffect: true},
		codeUnreachable:       {Status: http.StatusBadGateway, Remediation: "Check that the forge is reachable from the app, then send the request again.", NoEffect: true},
		codeRateLimited:       {Status: http.StatusTooManyRequests, Remediation: "The forge limits this credential's requests; send the request again after the Retry-After delay.", NoEffect: true, RetryAfter: time.Second},
		codeRefused:           {Status: http.StatusUnprocessableEntity, Remediation: "The forge refused the request the reason names; fix the credential's access, then check it again.", NoEffect: true},
		codeForbidden:         {Status: http.StatusForbidden, Remediation: "Ask an account that may change the app's forge connections to make this change.", NoEffect: true},
		codeAccountChanged:    {Status: http.StatusConflict, Remediation: "Use a credential of the account the connection acts as, or add the other account as a connection of its own.", NoEffect: true, Detail: reflect.TypeFor[AccountDetail]()},
		codeRefusedByApp:      {Status: http.StatusUnprocessableEntity, Remediation: "This app does not take the connection, for the reason it names.", NoEffect: true},
	}
}

// MissingGrantsError is a save whose credential the forge reads as lacking
// each of Grants; errors.Is reports it as [ErrCapsInsufficient].
type MissingGrantsError struct {
	Grants []forgeapi.GrantCap
}

func (e *MissingGrantsError) Error() string {
	var b strings.Builder
	b.WriteString(ErrCapsInsufficient.Error() + ":")
	for _, g := range e.Grants {
		b.WriteString(" " + string(g))
	}
	return b.String()
}

// Is reports target as [ErrCapsInsufficient].
func (*MissingGrantsError) Is(target error) bool { return target == ErrCapsInsufficient }

// owner maps forgewire's sentinels and error types to their codes; it is the
// table-level owner of the adapter, so each answers only on a row whose
// Codes list it.
func owner() *httpwire.Owner {
	return &httpwire.Owner{
		Name: "forgewire",
		Sentinels: map[string]error{
			"ErrConnectionChanged": ErrConnectionChanged, "ErrDraftInvalid": ErrDraftInvalid,
			"ErrSecretRetarget": ErrSecretRetarget, "ErrReconnectRequired": ErrReconnectRequired,
			"ErrOutcomeUnknown": ErrOutcomeUnknown, "ErrNothingSaved": ErrNothingSaved, "ErrCapsInsufficient": ErrCapsInsufficient,
			"ErrConfigInvalid": ErrConfigInvalid, "ErrVersionInvalid": ErrVersionInvalid,
			"ErrDeviceNotFound": ErrDeviceNotFound, "ErrDeviceBusy": ErrDeviceBusy,
			"ErrDevicePending": ErrDevicePending, "ErrGrantConsumed": ErrGrantConsumed,
			"ErrNotAuthorized": ErrNotAuthorized, "ErrClosed": ErrClosed, "ErrAccountChanged": ErrAccountChanged,
		},
		Types: map[string]reflect.Type{
			"MissingGrantsError": reflect.TypeFor[*MissingGrantsError](), "AccountChangedError": reflect.TypeFor[*AccountChangedError](),
			"RefusedError": reflect.TypeFor[*RefusedError](),
		},
		Outside: map[string]string{
			"ErrSecretRetarget":   "a row answers it as the person action secret_retarget, through RequirePerson",
			"ErrNothingSaved":     "a save or removal answers it as a store failure",
			"ErrConfigInvalid":    "New answers it at start, before any row is built",
			"ErrVersionInvalid":   "the binder refuses a malformed version as bad_query before forge.delete's handler",
			"ErrCapsInsufficient": "a save answers it as a MissingGrantsError, which carries the grants",
			"ErrAccountChanged":   "a row answers it as an AccountChangedError, which carries both logins",
			"ErrClosed":           "an app closes its Connector as it stops serving, so a row racing that answers internal_error",
		},
		Codes: ownerCodes,
	}
}

// messages is what each answer built here says to a person. A sentinel of
// [ownerCodes] with no Answer says its own text.
var messages = map[errcode.Code]string{ //nolint:gosec // G101: sentences for a person, no credential
	codeInvalid:                   "The connection is not valid.",
	codeReconnect:                 "The saved sign-in can no longer be used.",
	codeStoreFailed:               "The store failed, and nothing was written.",
	httpwire.CodeStoreUnavailable: "The store failed, and nothing was written.",
	codeDeviceUnsupported:         "This forge offers no device sign-in here.",
	codeDeviceExpired:             "The sign-in expired before it was approved.",
	codeDeviceDenied:              "The sign-in was denied on the forge.",
	codeCaps:                      "The credential lacks a grant that this app needs.",
	codeTokenInvalid:              "The forge does not accept the token.",
	codeAppKeyInvalid:             "The App key or its App id is not valid.",
	codeUnknownProduct:            "The address names no forge that this app can connect.",
	codeUnreachable:               "The forge could not be reached.",
	codeRateLimited:               "The forge takes no more requests from this app for now.",
	codeRefused:                   "The forge refused the request.",
	codeAccountChanged:            "The credential belongs to another account.",
	codeRefusedByApp:              "This app does not take the connection.",
}

// ownerCodes is the one table of what each sentinel answers; endedCode reads
// it too.
var ownerCodes = []httpwire.OwnerCode{
	{Type: reflect.TypeFor[*MissingGrantsError](), Code: codeCaps, Answer: func(err error, _ time.Time) *httpwire.Error {
		m, _ := errors.AsType[*MissingGrantsError](err)
		d := CapsDetail{Missing: []string{}}
		for _, g := range m.Grants {
			d.Missing = append(d.Missing, string(g))
		}
		return &httpwire.Error{Code: codeCaps, Message: messages[codeCaps], Detail: d}
	}},
	{Type: reflect.TypeFor[*AccountChangedError](), Code: codeAccountChanged, Answer: func(err error, _ time.Time) *httpwire.Error {
		a, _ := errors.AsType[*AccountChangedError](err)
		return &httpwire.Error{
			Code: codeAccountChanged, Message: messages[codeAccountChanged],
			Detail: AccountDetail{Saved: a.Saved, Found: a.Found},
		}
	}},
	{Type: reflect.TypeFor[*RefusedError](), Code: codeRefusedByApp, Answer: func(err error, _ time.Time) *httpwire.Error {
		r, _ := errors.AsType[*RefusedError](err)
		return &httpwire.Error{Code: codeRefusedByApp, Message: messages[codeRefusedByApp], Reason: r.Reason}
	}},
	{Err: ErrNotAuthorized, Code: codeForbidden},
	{Err: ErrConnectionChanged, Code: codeChanged},
	{Err: ErrDraftInvalid, Code: codeInvalid, Answer: func(error, time.Time) *httpwire.Error {
		return &httpwire.Error{Code: codeInvalid, Message: messages[codeInvalid], Reason: reasonDraft}
	}},
	{Err: ErrReconnectRequired, Code: codeReconnect},
	{Err: ErrOutcomeUnknown, Code: httpwire.CodeOutcomeUnknown},
	{Err: ErrDeviceNotFound, Code: httpwire.CodeNotFound},
	{Err: ErrDeviceBusy, Code: codeDeviceBusy},
	{Err: ErrDevicePending, Code: codeDevicePending},
	{Err: ErrGrantConsumed, Code: codeConsumed},
}

// The base's codes a row answers as connection_invalid or by a device code
// of its own; every other base code goes by its kind.
var (
	invalidCodes = []string{
		forgeapi.CodeConnectionInvalid, forgeapi.CodeRequestInvalid, forgeapi.CodePlaintextRefused,
		forgeapi.CodePrivateAddressRefused, forgeapi.CodeHeaderReserved, forgeapi.CodeTLSRefused,
	}
	baseCodes = map[string]errcode.Code{
		forgeapi.CodeFamilyUndetected: codeUnknownProduct, forgeapi.CodeFamilyMismatch: codeUnknownProduct,
		forgeapi.CodeGrantUnsupported: codeDeviceUnsupported, forgeapi.CodeGrantExpired: codeDeviceExpired,
		forgeapi.CodeGrantDenied: codeDeviceDenied, forgeapi.CodeAppKeyInvalid: codeAppKeyInvalid, forgeapi.CodeAppKeyTooLarge: codeAppKeyInvalid,
		forgeapi.CodeReconnectRequired: codeReconnect,
	}
)

// wireError answers err as a row returns it: an Authorize error as
// [ErrNotAuthorized] where it wraps it, else as one that answers
// internal_error; a consumer's [RefusedError] as itself, whatever it is joined
// with; a forgewire sentinel as itself, for the owner to map; a
// base error as forgewire's code for it, with the base's code as its reason, the
// wait it states and a sentence that quotes nothing of the forge;
// any other error as itself, which answers internal_error unless it is an
// *httpwire.Error the row lists.
func wireError(err error) error {
	if _, ok := errors.AsType[*authorityError](err); ok {
		if errors.Is(err, ErrNotAuthorized) {
			return ErrNotAuthorized
		}
		return errAuthorizeFailed
	}
	if refused, ok := errors.AsType[*RefusedError](err); ok {
		return refused
	}
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok || sentinelCode(err) != "" {
		return err
	}
	e := &httpwire.Error{Code: baseCode(fe), Reason: fe.Code}
	if e.Code == codeStoreFailed {
		if fe.Retryable {
			e.Code = httpwire.CodeStoreUnavailable
		}
		e.Reason = ""
	}
	e.Message = messages[e.Code]
	switch e.Code {
	case codeRateLimited:
		e.RetryAfter = max(fe.RetryAfter, time.Second)
	case codeUnreachable:
		e.RetryAfter = fe.RetryAfter
		e.Message = cmp.Or(fe.Describe(), e.Message)
	case codeRefused:
		e.Message = cmp.Or(fe.Describe(), e.Message)
	}
	return e
}

// errAuthorizeFailed is a row's Authorize error that is no refusal; it
// wraps nothing, so no code the hook's error carries reaches the answer.
var errAuthorizeFailed = errors.New("forgewire: Authorize failed")

// baseCode answers the code a base error is answered with.
func baseCode(fe *forgeapi.Error) errcode.Code {
	if c, ok := baseCodes[fe.Code]; ok {
		return c
	}
	switch {
	case fe.Code == forgeapi.CodeStoreFailed:
		return codeStoreFailed
	case slices.Contains(invalidCodes, fe.Code):
		return codeInvalid
	case fe.Kind == forgeapi.KindUnauthorized:
		return codeTokenInvalid
	case fe.Kind == forgeapi.KindRateLimited || fe.Kind == forgeapi.KindDeferred:
		return codeRateLimited
	case fe.Kind == forgeapi.KindTransient:
		return codeUnreachable
	}
	return codeRefused
}

// sentinelCode answers the code ownerCodes gives err, "" for none.
func sentinelCode(err error) errcode.Code {
	for _, oc := range ownerCodes {
		if oc.Err != nil && errors.Is(err, oc.Err) {
			return oc.Code
		}
	}
	return ""
}

// endedCode answers the code an ended sign-in's error is answered with.
func endedCode(err error) string {
	if c := sentinelCode(err); c != "" {
		return string(c)
	}
	if fe, ok := errors.AsType[*forgeapi.Error](err); ok {
		return string(baseCode(fe))
	}
	return string(httpwire.CodeInternalError)
}

package forgewire

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/httpwire"
)

// TestWireErrorAnswersEachRefusalWithItsCode holds each refusal class the
// rows meet to its wire code: forgewire's own sentinels pass through for the
// owner, and the base's errors take forgewire's code with the base's as the
// reason.
func TestWireErrorAnswersEachRefusalWithItsCode(t *testing.T) {
	base := func(code string, kind forgeapi.ErrorKind) error {
		return &forgeapi.Error{Code: code, Kind: kind}
	}
	for _, test := range []struct {
		err    error
		name   string
		code   errcode.Code
		reason string
		// message is the sentence, where the row holds it to one.
		message string
		wait    time.Duration
		// owner marks a forgewire sentinel, passed through for the owner.
		owner bool
	}{
		{name: "a_changed_connection", err: ErrConnectionChanged, code: codeChanged, owner: true},
		{name: "a_consumed_grant", err: grantConsumed(opSave, forgeapi.FamilyGitHub), code: codeConsumed, owner: true},
		{name: "an_unknown_outcome", err: outcomeUnknown(opSave, forgeapi.FamilyGitHub, errStoreFault), code: httpwire.CodeOutcomeUnknown, owner: true},
		{name: "a_lost_store", err: storeFailed(opSave, forgeapi.FamilyGitHub, creds.ErrClosed, false), code: codeStoreFailed},
		{name: "a_store_that_may_recover", err: storeFailed(opSave, forgeapi.FamilyGitHub, errStoreFault, true), code: httpwire.CodeStoreUnavailable},
		{name: "an_invalid_connection", err: base(forgeapi.CodeConnectionInvalid, forgeapi.KindUnknown), code: codeInvalid, reason: forgeapi.CodeConnectionInvalid},
		{name: "plain_http", err: base(forgeapi.CodePlaintextRefused, forgeapi.KindUnknown), code: codeInvalid, reason: forgeapi.CodePlaintextRefused},
		{name: "a_redirect", err: base(forgeapi.CodeRedirectRefused, forgeapi.KindUpstream), code: codeInvalid, reason: forgeapi.CodeRedirectRefused, message: textLeadsOn},
		{name: "another_kind_of_forge", err: base(forgeapi.CodeFamilyMismatch, forgeapi.KindUnknown), code: codeUnknownProduct, reason: forgeapi.CodeFamilyMismatch, message: "The site at this address is not the kind of forge that was chosen."},
		{name: "a_forge_that_is_down_while_it_is_looked_for", err: &forgeapi.Error{Code: forgeapi.CodeFamilyUndetected, Kind: forgeapi.KindUpstream, Status: http.StatusServiceUnavailable}, code: codeUnreachable, reason: forgeapi.CodeFamilyUndetected, message: "The server is not available at the moment."},
		{name: "a_call_out_of_time", err: fmt.Errorf("detect: %w", context.DeadlineExceeded), code: codeUnreachable, message: textNoAnswer},
		{name: "no_forge_at_the_address", err: base(forgeapi.CodeFamilyUndetected, forgeapi.KindUnknown), code: codeUnknownProduct, reason: forgeapi.CodeFamilyUndetected},
		{name: "a_refused_token", err: base("", forgeapi.KindUnauthorized), code: codeTokenInvalid},
		{name: "an_unreachable_forge", err: base(forgeapi.CodeUnreachable, forgeapi.KindTransient), code: codeUnreachable, reason: forgeapi.CodeUnreachable},
		{name: "an_unreachable_forge_stating_a_wait", err: &forgeapi.Error{Kind: forgeapi.KindTransient, RetryAfter: 30 * time.Second}, code: codeUnreachable, wait: 30 * time.Second},
		{name: "a_forge_with_a_fault_of_its_own", err: &forgeapi.Error{Kind: forgeapi.KindUpstream, Status: http.StatusBadGateway}, code: codeUnreachable},
		{name: "a_rate_limit", err: &forgeapi.Error{Kind: forgeapi.KindRateLimited, RetryAfter: 30 * time.Second}, code: codeRateLimited, wait: 30 * time.Second},
		{name: "a_hold_with_no_wait", err: base(forgeapi.CodeReserveHeld, forgeapi.KindDeferred), code: codeRateLimited, reason: forgeapi.CodeReserveHeld, wait: time.Second},
		{name: "a_scope_refusal", err: base(forgeapi.CodeScopeInsufficient, forgeapi.KindForbidden), code: codeRefused, reason: forgeapi.CodeScopeInsufficient},
		{name: "no_device_sign_in", err: base(forgeapi.CodeGrantUnsupported, forgeapi.KindUnsupported), code: codeDeviceUnsupported, reason: forgeapi.CodeGrantUnsupported},
		{name: "an_expired_grant", err: base(forgeapi.CodeGrantExpired, forgeapi.KindUnknown), code: codeDeviceExpired, reason: forgeapi.CodeGrantExpired},
		{name: "a_denied_grant", err: base(forgeapi.CodeGrantDenied, forgeapi.KindUnknown), code: codeDeviceDenied, reason: forgeapi.CodeGrantDenied},
		{name: "a_bad_app_key", err: base(forgeapi.CodeAppKeyInvalid, forgeapi.KindUnknown), code: codeAppKeyInvalid, reason: forgeapi.CodeAppKeyInvalid},
		{name: "a_large_app_key", err: base(forgeapi.CodeAppKeyTooLarge, forgeapi.KindUnknown), code: codeAppKeyInvalid, reason: forgeapi.CodeAppKeyTooLarge},
		{name: "a_reconnect", err: base(forgeapi.CodeReconnectRequired, forgeapi.KindUnauthorized), code: codeReconnect, reason: forgeapi.CodeReconnectRequired},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := wireError(test.err)
			if test.owner {
				if c := sentinelCode(got); c != test.code {
					t.Errorf("wireError = %v answering %q, want %q through the owner", got, c, test.code)
				}
				return
			}
			var e *httpwire.Error
			if !errors.As(got, &e) || e.Code != test.code || e.Reason != test.reason || e.RetryAfter != test.wait {
				t.Errorf("wireError = %+v, want code %q, reason %q, wait %v", got, test.code, test.reason, test.wait)
			}
			if e != nil && (e.Message == "" || test.message != "" && e.Message != test.message) {
				t.Errorf("the message is %q, want %q or any other sentence", e.Message, test.message)
			}
		})
	}
	t.Run("nil", func(t *testing.T) {
		if err := wireError(nil); err != nil {
			t.Errorf("wireError(nil) = %v", err)
		}
	})
	t.Run("an_error_the_base_did_not_give", func(t *testing.T) {
		other := errors.New("consumer text")
		if got := wireError(other); got != other {
			t.Errorf("wireError = %v, want it unchanged, which answers internal_error", got)
		}
	})
}

// TestEveryCodeHasAMessage holds each code of forgewire to a sentence of its
// own or a sentinel's text, so no answer leaves the message empty.
func TestEveryCodeHasAMessage(t *testing.T) {
	for code := range specs() {
		byText := slices.ContainsFunc(ownerCodes, func(oc httpwire.OwnerCode) bool {
			return oc.Code == code && oc.Err != nil && oc.Answer == nil
		})
		if messages[code] == "" && !byText {
			t.Errorf("%s has no message", code)
		}
	}
	for _, oc := range ownerCodes {
		if oc.Answer == nil {
			continue
		}
		err := oc.Err
		if err == nil {
			err, _ = reflect.TypeAssert[error](reflect.New(oc.Type.Elem()))
		}
		if e := oc.Answer(err, time.Now()); e.Message == "" {
			t.Errorf("the answer to %v has no message", err)
		}
	}
}

func TestEndedCodeNamesWhySignInEnded(t *testing.T) {
	for _, test := range []struct {
		err  error
		want string
	}{
		{ErrConnectionChanged, "connection_changed"},
		{ErrDeviceNotFound, "not_found"},
		{&forgeapi.Error{Code: forgeapi.CodeGrantExpired}, "forge_device_expired"},
		{&forgeapi.Error{Code: forgeapi.CodeGrantDenied}, "forge_device_denied"},
		{errors.New("other"), "internal_error"},
	} {
		if got := endedCode(test.err); got != test.want {
			t.Errorf("endedCode(%v) = %q, want %q", test.err, got, test.want)
		}
	}
}

func TestTypedRefusalsAnswerTheirCode(t *testing.T) {
	answer := func(err error) *httpwire.Error {
		for _, oc := range ownerCodes {
			switch {
			case oc.Code == codeAccountChanged && errors.As(err, new(*AccountChangedError)), oc.Code == codeRefusedByApp && errors.As(err, new(*RefusedError)):
				return oc.Answer(err, time.Now())
			}
		}
		return nil
	}
	if e := answer(&AccountChangedError{Saved: "one", Found: "two"}); e == nil || e.Detail != (AccountDetail{Saved: "one", Found: "two"}) {
		t.Errorf("another account = %+v, want both logins", e)
	}
	if e := answer(&RefusedError{Reason: "why"}); e == nil || e.Reason != "why" {
		t.Errorf("the consumer's refusal = %+v, want its reason", e)
	}
	for _, err := range []error{&AccountChangedError{}, &RefusedError{}} {
		if got := wireError(err); got != err {
			t.Errorf("wireError(%v) = %v, want it unchanged for the owner", err, got)
		}
	}
	own := &RefusedError{Reason: "why"}
	if got := wireError(fmt.Errorf("%w: %w", own, &forgeapi.Error{Code: forgeapi.CodeRequestInvalid})); got != error(own) {
		t.Errorf("a refusal beside a forge's error = %v, want the consumer's own", got)
	}
}

func TestMissingGrantsNamesEachGrant(t *testing.T) {
	err := error(&MissingGrantsError{Grants: []forgeapi.GrantCap{forgeapi.CapReadMergeState}})
	if !errors.Is(err, ErrCapsInsufficient) {
		t.Errorf("errors.Is(%v, ErrCapsInsufficient) = false", err)
	}
	e := ownerCodes[0].Answer(err, time.Now())
	d, ok := e.Detail.(CapsDetail)
	if e.Code != codeCaps || !ok || len(d.Missing) != 1 || d.Missing[0] != string(forgeapi.CapReadMergeState) {
		t.Errorf("answer = %+v, want forge_caps_insufficient naming read_merge_state", e)
	}
}

// TestOnlyTheAppsRefusalAnswersAnAuthorizationStatus pins that 401 and 403
// stay the app's answer about its own caller (RFC 9110 15.5.2, 15.5.4):
// connection_forbidden is the one forgewire code at 403, none answers 401,
// and the person declining the device sign-in answers 409.
func TestOnlyTheAppsRefusalAnswersAnAuthorizationStatus(t *testing.T) {
	for code, spec := range specs() {
		switch {
		case code == codeForbidden && spec.Status != http.StatusForbidden:
			t.Errorf("%s answers %d, want 403", code, spec.Status)
		case code != codeForbidden && (spec.Status == http.StatusUnauthorized || spec.Status == http.StatusForbidden):
			t.Errorf("%s answers %d; a forge's refusal never answers 401 or 403", code, spec.Status)
		}
	}
	if got := specs()[codeDeviceDenied].Status; got != http.StatusConflict {
		t.Errorf("forge_device_denied answers %d, want 409", got)
	}
}

package creds

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/limits"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/observe"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// The texts an App source's own refusals carry, none quoting GitHub.
const (
	textEarlyRejection   = "GitHub rejected a token minted under a minute earlier, so the App source waits before minting again"
	textUnreadMint       = "GitHub answered the token request with no token or no future expiry"
	textNoInstallationID = "GitHub answered the installation lookup with no installation ID"
	textNoInstallation   = "the GitHub App has no installation: install it on the account the source serves"
	textRepeats          = "GitHub answered the App's request with a body the decode refused, which a resend would meet again"
	textUnread403        = "GitHub refused the App with a body not read whole, so whether it is a rate limit or a missing permission is unknown"
	textLimited          = "GitHub rate-limited the App's request"
	textForbidden        = "GitHub refused the App: the installation is suspended or lacks a permission the grant asks for"
	textEnterpriseGrant  = "the installation is an enterprise one, whose token GitHub does not narrow: build the source with FullGrant"
	textReinstalled      = "the App was installed again under another installation ID: build a new source"
)

// failClass is what one failed App request does to the source's standing.
type failClass int

const (
	// failCaller moves no standing: the caller's own cancel, an attempt its
	// hook refused, or a request this library's governor held.
	failCaller failClass = iota + 1
	// failUnsent left nothing on the wire and may be sent again in the call.
	failUnsent
	// failTransient is what no person repairs: it moves the standing only by
	// re-arming a standing refusal's wait.
	failTransient
	// failLimited holds every request for the wait GitHub stated.
	failLimited
	// failRefused is an answer a resend would meet again, held as a stateless
	// limit is.
	failRefused
	// failEnded is a refusal only a person repairs, held until a mint after
	// the wait succeeds.
	failEnded
	// failChanged is a lookup finding another installation than the one the
	// source holds: the source ends for its life.
	failChanged
)

// appFailure is one failed App request: the refusal the source answers, or the
// caller's own context error where it is raw; the wait GitHub stated; and
// the answered status and the text its outcome line carries.
type appFailure struct {
	raw     error
	refusal *transport.Failure
	text    string
	wait    time.Duration
	status  int
	class   failClass
	// held and found are a reinstall's installation IDs.
	held, found int64
}

func (f *appFailure) error() error {
	if f.refusal != nil {
		return link.ErrorOf(f.refusal)
	}
	return f.raw
}

// bound is ctx for one call of op: its observer calls captured into b, and
// every exchange under the connection's one operation deadline.
func (s *AppSource) bound(ctx context.Context, b *observe.Batch, op string) (context.Context, context.CancelFunc) {
	return context.WithTimeout(transport.Call(observe.With(ctx, b), op), max(s.core.Budget().OperationTimeout, 0))
}

// renew mints one token under the source's minter and settles the source's
// standing by how the mint ended. A failure that moved no standing is
// answered as it is, with no outcome.
func (s *AppSource) renew(ctx context.Context, b *observe.Batch, op string) (mintedToken, error) {
	s.setMinting(true)
	defer s.setMinting(false)
	call, cancel := s.bound(ctx, b, op)
	defer cancel()
	next, f := s.minted(call, op)
	if f == nil {
		s.mu.Lock()
		s.ended, s.endedN, s.limitN, s.refusedN = false, 0, 0, 0
		s.mu.Unlock()
		s.outcome(b, forgeapi.CredValid, &appFailure{status: next.status}, false)
		return next, nil
	}
	if f.class == failCaller {
		return mintedToken{}, f.error()
	}
	reached, err := s.settle(f)
	s.outcome(b, reached, f, f.class == failLimited)
	return mintedToken{}, err
}

func (s *AppSource) setMinting(minting bool) {
	s.mu.Lock()
	s.minting = minting
	s.mu.Unlock()
}

// minted resolves the installation and sends its mint, sending the mint
// again only after an attempt the transport did not send, with a doubling
// pause, within the connection's retries and its operation deadline.
func (s *AppSource) minted(ctx context.Context, op string) (mintedToken, *appFailure) {
	id, f := s.installation(ctx, op)
	if f != nil {
		return mintedToken{}, f
	}
	if s.narrowedEnterprise() {
		g := appRefusal(forgeapi.CodeAppGrantInvalid, codes.KindUnknown, heard{}, textEnterpriseGrant)
		g.Op = op
		return mintedToken{}, &appFailure{refusal: &g, class: failEnded, text: textEnterpriseGrant}
	}
	for attempt := 1; ; attempt++ {
		next, f := s.mintOnce(ctx, op, id)
		if f != nil && f.status == http.StatusNotFound && s.install.by != selectByID {
			s.mu.Lock()
			s.relook = true
			s.mu.Unlock()
		}
		if f == nil || f.class != failUnsent {
			return next, f
		}
		if attempt > s.core.Budget().Retries || !s.backOff(ctx, op, attempt) {
			if errors.Is(ctx.Err(), context.Canceled) {
				return mintedToken{}, &appFailure{raw: ctx.Err(), class: failCaller}
			}
			f.class = failTransient
			return mintedToken{}, f
		}
	}
}

// backOff waits before the attempt-th resend, doubling from retryBase, and
// reports whether it may be sent: not where ctx's deadline cannot hold the
// wait, nor where ctx ends during it.
func (s *AppSource) backOff(ctx context.Context, op string, attempt int) bool {
	wait := retryBase << (attempt - 1)
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < wait {
		return false
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		return false
	}
	if retried := s.core.Counters().Retried; retried != nil {
		label := transport.Own(op)
		observe.Emit(ctx, func() { retried(transport.ProductGitHub, label) })
	}
	return true
}

// mintAnswer is GitHub's answer to a token request:
// https://docs.github.com/en/rest/apps/apps#create-an-installation-access-token-for-an-app
type mintAnswer struct {
	Token                  *decodedSecret    `json:"token"`
	Permissions            map[string]string `json:"permissions"`
	ExpiresAt              string            `json:"expires_at"`
	RepositorySelection    string            `json:"repository_selection"`
	SingleFile             string            `json:"single_file"`
	Repositories           []repositoryName  `json:"repositories"`
	SingleFilePaths        []string          `json:"single_file_paths"`
	HasMultipleSingleFiles bool              `json:"has_multiple_single_files"`
}

// repositoryName is the member of a repository object a mint's answer is
// read for.
type repositoryName struct {
	FullName string `json:"full_name"`
}

// grant is the grant GitHub says the answered token carries.
func (a *mintAnswer) grant() answeredGrant {
	g := answeredGrant{
		permissions: a.Permissions, singleFile: a.SingleFile, singleFilePaths: a.SingleFilePaths,
		multipleSingleFiles: a.HasMultipleSingleFiles,
	}
	switch a.RepositorySelection {
	case "all":
		g.selection = RepositoriesAll
	case "selected":
		g.selection = RepositoriesSelected
	}
	for _, r := range a.Repositories {
		g.repositories = append(g.repositories, r.FullName)
	}
	return g
}

// mintOnce sends installation id's mint once: an ExchangeMint the transport
// sends at most once and never redirects, since a hop would send the App's
// JWT and the grant again.
func (s *AppSource) mintOnce(ctx context.Context, op string, id int64) (mintedToken, *appFailure) {
	req := &transport.Request{
		Op: op, Method: http.MethodPost, Path: "/app/installations/" + strconv.FormatInt(id, 10) + "/access_tokens",
		Body: s.grant.body(), Exchange: transport.ExchangeMint, Replay: transport.ReplayNone, NoRedirect: true,
	}
	sent := time.Now()
	resp, err := s.core.Do(ctx, req)
	if err != nil {
		return mintedToken{}, s.failed(op, resp, err)
	}
	answered := time.Now()
	var a mintAnswer
	if err := transport.Decode(&transport.Row{}, resp.Body, &a); err != nil {
		return mintedToken{}, malformed(op, heardOn(resp), textUnreadMint)
	}
	if a.Token != nil && !a.Token.IsZero() {
		if expiry, err := time.Parse(time.RFC3339, a.ExpiresAt); err == nil && expiry.After(answered) {
			return mintedToken{
				sent: sent, answered: answered, expiry: expiry, token: a.Token.Secret, grant: a.grant(), status: resp.Status,
			}, nil
		}
	}
	return mintedToken{}, malformed(op, heardOn(resp), textUnreadMint)
}

// installationAnswer is the members of an installation object a lookup reads.
type installationAnswer struct {
	TargetType string `json:"target_type"`
	ID         int64  `json:"id"`
	AppID      int64  `json:"app_id"`
}

// enterprise reports whether the installation is on an enterprise account:
// https://docs.github.com/en/enterprise-cloud@latest/rest/apps/apps#get-an-enterprise-installation-for-the-authenticated-app
func (a *installationAnswer) enterprise() bool { return a.TargetType == "Enterprise" }

// installation answers the installation ID, remembered or looked up. A
// selector whose mint GitHub answered 404 looks up again, and a lookup
// answering another ID than the one held is a reinstall, which the source
// never follows. A lookup is a read, which the transport retries within the
// connection's budget.
func (s *AppSource) installation(ctx context.Context, op string) (int64, *appFailure) {
	s.mu.Lock()
	held, relook := s.id, s.relook
	s.mu.Unlock()
	if held != 0 && !relook {
		return held, nil
	}
	resp, err := s.core.Do(ctx, s.install.lookup(op))
	if err != nil {
		return 0, s.failed(op, resp, err)
	}
	one, f := s.installationIn(op, resp)
	if f != nil {
		return 0, f
	}
	if held != 0 && one.ID != held {
		g := appRefusal(forgeapi.CodeCredentialChanged, codes.KindConflict, heardOn(resp), textReinstalled)
		g.Op = op
		return 0, &appFailure{refusal: &g, status: resp.Status, class: failChanged, text: textReinstalled, held: held, found: one.ID}
	}
	s.mu.Lock()
	s.id, s.relook, s.enterprise = one.ID, false, s.enterprise || one.enterprise()
	if s.app == 0 && one.AppID > 0 {
		s.app = one.AppID
	}
	s.mu.Unlock()
	return one.ID, nil
}

// installationIn reads the installation out of a lookup's answer. An App
// that lists no installation, or more than one for [OnlyInstallation], needs
// a person to install it or to name one.
func (s *AppSource) installationIn(op string, resp *transport.Response) (installationAnswer, *appFailure) {
	if s.install.by != selectOnly {
		var one installationAnswer
		if err := transport.Decode(&transport.Row{}, resp.Body, &one); err != nil || one.ID <= 0 {
			return installationAnswer{}, malformed(op, heardOn(resp), textNoInstallationID)
		}
		return one, nil
	}
	var list []installationAnswer
	if err := transport.Decode(&transport.Row{}, resp.Body, &list); err != nil {
		return installationAnswer{}, malformed(op, heardOn(resp), textNoInstallationID)
	}
	switch n := len(list); {
	case n == 0:
		return installationAnswer{}, ended(op, heardOn(resp), codes.KindNotFound, textNoInstallation)
	case n == 1 && list[0].ID > 0:
		return list[0], nil
	case n == 1:
		return installationAnswer{}, malformed(op, heardOn(resp), textNoInstallationID)
	case n >= maxListedInstallations:
		return installationAnswer{}, ended(op, heardOn(resp), codes.KindNotFound,
			fmt.Sprintf("the GitHub App has at least %d installations, so OnlyInstallation names none", n))
	default:
		return installationAnswer{}, ended(op, heardOn(resp), codes.KindNotFound,
			fmt.Sprintf("the GitHub App has %d installations, so OnlyInstallation names none", n))
	}
}

// failed classifies a request the transport answered err to, resp being the
// answer it read, nil where it read none. The dispatch decides first, then a
// verdict the status and headers state whatever became of the body: GitHub's
// throttle, then the refusals only a person repairs. A body a resend would
// meet again is held; everything else is transient and not sent again in the
// call, since a mint that may have reached GitHub may have mintedToken a token.
func (*AppSource) failed(op string, resp *transport.Response, err error) *appFailure {
	fe, ok := errors.AsType[*transport.Failure](err)
	switch {
	case !ok:
		f := &appFailure{raw: err, class: failTransient, text: "the call ended"}
		if errors.Is(err, context.Canceled) {
			f.class = failCaller
		}
		return f
	case fe.Dispatch == transport.DispatchUnsent:
		f := &appFailure{refusal: asSource(fe), class: failTransient, text: "the request was not sent"}
		switch {
		case fe.Code == codes.AttemptRefused, fe.Kind == codes.KindDeferred:
			f.class = failCaller
		case fe.Retryable:
			f.class = failUnsent
		}
		return f
	case fe.Dispatch != transport.DispatchAnswered:
		return lost(fe, 0)
	}
	return answeredFailure(op, resp, fe)
}

// answeredFailure classifies a failure whose status line was read.
func answeredFailure(op string, resp *transport.Response, fe *transport.Failure) *appFailure {
	h, body := answerOf(limits.ProductGitHub, resp, fe)
	status := h.status
	switch {
	case h.reading.Limited:
		f := asSource(fe)
		f.Kind, f.Retryable, f.Message = codes.KindRateLimited, true, transport.Own(textLimited)
		return &appFailure{refusal: f, wait: min(waitOf(&h.reading, time.Now()), statedCeiling), status: status, class: failLimited, text: textLimited}
	case status == http.StatusUnauthorized:
		return ended(op, h, codes.KindUnauthorized, "GitHub rejected the App JWT: the key is not this App's, or this host's clock is beyond GitHub's skew limit")
	case status == http.StatusNotFound:
		return ended(op, h, codes.KindNotFound, "GitHub found no installation of the App for the source's selector")
	case status == http.StatusUnprocessableEntity:
		// GitHub documents one description for a 422 from the token
		// endpoint whatever its cause, so no text of it is matched:
		// https://docs.github.com/en/rest/apps/apps#create-an-installation-access-token-for-an-app
		return ended(op, h, codes.KindUpstream, "GitHub refused the request as invalid: the grant's repositories or permissions are the likely cause")
	case status == http.StatusForbidden && unreadBody(body):
		return repeats(op, h, heldCode(fe), textUnread403)
	case status == http.StatusForbidden:
		return ended(op, h, codes.KindForbidden, textForbidden)
	case status >= 200 && status < 300 && (fe.BodyRefused || fe.Code == codes.ResponseTooLarge):
		return repeats(op, h, heldCode(fe), textRepeats)
	}
	return lost(fe, status)
}

// unreadBody reports whether a refusal's body was not read whole: cut off,
// over the answer bound, or one the bounded decode refuses, whose message
// is unknown rather than absent.
func unreadBody(body []byte) bool {
	if body == nil {
		return true
	}
	var m struct {
		Message string `json:"message"`
	}
	err := transport.Decode(&transport.Row{}, body, &m)
	return err != nil && limits.DecodeRefused(body, err)
}

func heldCode(fe *transport.Failure) string {
	if fe.Code == codes.ResponseTooLarge {
		return forgeapi.CodeResponseTooLarge
	}
	return forgeapi.CodeValidation
}

// lost is a request that may have reached GitHub and whose answer settles
// nothing: transient and retryable, though not sent again in the call.
func lost(fe *transport.Failure, status int) *appFailure {
	f := asSource(fe)
	f.Kind, f.Retryable = codes.KindTransient, true
	return &appFailure{refusal: f, status: status, class: failTransient, text: "the answer settled nothing"}
}

// malformed is a 2xx answer the source cannot read and no person repairs. A
// body the bounded decode refuses never reaches it: the transport's whole-body
// check refuses every repeat this package's decode does, as BodyRefused.
func malformed(op string, h heard, text string) *appFailure {
	f := appRefusal(forgeapi.CodeValidation, codes.KindTransient, h, text)
	f.Op = op
	return &appFailure{refusal: &f, status: h.status, class: failTransient, text: text}
}

func repeats(op string, h heard, code, text string) *appFailure {
	f := appRefusal(code, codes.KindUpstream, h, text)
	f.Op = op
	return &appFailure{refusal: &f, status: h.status, class: failRefused, text: text}
}

func ended(op string, h heard, kind codes.Kind, text string) *appFailure {
	f := appRefusal(forgeapi.CodeReconnectRequired, kind, h, text)
	f.Op = op
	return &appFailure{refusal: &f, status: h.status, class: failEnded, text: text}
}

// appRefusal is the source's refusal, carrying h, GitHub's answer to the
// source's own request, the zero heard where it sent none.
func appRefusal(code string, kind codes.Kind, h heard, text string) transport.Failure {
	f := transport.Failure{
		Code: code, Family: transport.ProductGitHub, Source: true, Kind: kind,
		Retryable: transport.Retryable(kind, h.status), Message: transport.Own(text),
	}
	return *h.on(&f)
}

// heardOn is resp as a refusal of GitHub's answer reports it.
func heardOn(resp *transport.Response) heard {
	h, _ := answerOf(limits.ProductGitHub, resp, nil)
	return h
}

// settle applies f to the source's standing and answers the state it reached
// with the error the caller receives, which carries the wait in force. A
// failure that is not terminal while a terminal refusal stands re-arms that
// refusal's current wait, so a GitHub outage does not turn every call into a
// fresh try.
func (s *AppSource) settle(f *appFailure) (forgeapi.CredState, error) {
	if f.class == failCaller {
		return s.State(), f.error()
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if f.class != failEnded && f.class != failChanged && s.ended {
		s.extend(&hold{until: now.Add(doubling(reprobeFirst, reprobeCeiling, max(s.endedN-1, 0))), refusal: s.endedBy})
	}
	switch f.class {
	case failChanged:
		s.ended, s.changed, s.endedBy, s.cached = true, true, *f.refusal, mintedToken{}
	case failEnded:
		s.ended, s.endedBy = true, *f.refusal
		s.extend(&hold{until: now.Add(doubling(reprobeFirst, reprobeCeiling, s.endedN)), refusal: *f.refusal})
		s.endedN++
	case failLimited:
		wait := f.wait
		if wait <= 0 {
			wait = doubling(limitFirst, limitCeiling, s.limitN)
			s.limitN++
		}
		s.extend(&hold{until: now.Add(wait), refusal: *f.refusal})
	case failRefused:
		s.extend(&hold{until: now.Add(doubling(limitFirst, limitCeiling, s.refusedN)), refusal: *f.refusal})
		s.refusedN++
	case failCaller, failUnsent, failTransient:
	}
	if f.class == failEnded || f.class == failLimited || f.class == failRefused {
		f.refusal.RetryAfter = s.wait.until.Sub(now)
	}
	if s.ended {
		return forgeapi.CredReconnectRequired, f.error()
	}
	return forgeapi.CredRefreshDue, f.error()
}

// outcome counts and logs, through b, one mint ending at reached with f's
// status: at Info where it reached CredValid or GitHub throttled it, else at
// Warn naming f's text, and a reinstall's two installation IDs. The line
// never names a token.
func (s *AppSource) outcome(b *observe.Batch, reached forgeapi.CredState, f *appFailure, throttled bool) {
	status, failure, held, found := f.status, f.text, f.held, f.found
	logger, count, instance := s.core.Logger(), s.core.Counters().RefreshOutcome, s.instance
	level := slog.LevelWarn
	if reached == forgeapi.CredValid || throttled {
		level = slog.LevelInfo
	}
	b.Add(func() {
		if count != nil {
			count(transport.ProductGitHub, int(reached))
		}
		if found != 0 {
			logger.Log(context.Background(), level, "forgeapi credential refresh", "family", forgeapi.FamilyGitHub.String(),
				"instance", instance, "state", reached.String(), "status", status, "failure", failure,
				"installation", held, "found", found)
			return
		}
		logger.Log(context.Background(), level, "forgeapi credential refresh", "family", forgeapi.FamilyGitHub.String(),
			"instance", instance, "state", reached.String(), "status", status, "failure", failure)
	})
}

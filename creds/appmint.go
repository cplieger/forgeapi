package creds

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/githublimit"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// failClass is what one failed App request does to the source's standing.
type failClass int

const (
	// failTransient is what no human can repair: it moves the standing only
	// by re-arming a standing terminal refusal's re-probe wait.
	failTransient failClass = iota
	// failLimited sets the instant before which nothing is sent.
	failLimited
	// failRefused is an answer a resend would meet again and no human need
	// repair: a non-2xx whose status settles nothing, a 2xx body the decode
	// refused, and a body this library did not read whole on a 2xx or on a
	// 403. It sets the instant as a stateless limit does.
	failRefused
	// failEnded is terminal until a re-probe succeeds.
	failEnded
)

// failure is one failed App request: its error, the status GitHub answered,
// zero where none did, and for a rate limit the wait GitHub stated, zero where
// it stated none.
type failure struct {
	err    error
	wait   time.Duration
	status int
	class  failClass
}

// renewOwned mints one token under the source's owner ([AppSource.retrying]).
// A re-probe after a terminal answer forgets the installation ID first
// ([AppSource.forget]). A caller's own cancel, or an attempt the attempt hook
// refused, moves no standing: GitHub answered nothing, and the source's one
// re-probe is not spent on it.
func (s *AppSource) renewOwned(ctx context.Context, op string) (issued, error) {
	s.mu.Lock()
	if s.ended != nil {
		s.forget()
	}
	s.mu.Unlock()
	ep, err := s.open()
	if err != nil {
		return issued{}, err
	}
	defer ep.Close()
	var next issued
	var status int
	f := s.retrying(ctx, ep, op, func(ctx context.Context) (f *failure) {
		next, status, f = s.mintOnce(ctx, ep, op)
		return f
	})
	if f == nil {
		s.mu.Lock()
		s.ended, s.endedN, s.limitN, s.refusedN = nil, 0, 0, 0
		s.mu.Unlock()
		s.renew.outcome(forgeapi.FamilyGitHub, s.instance, forgeapi.CredValid, status, "")
		return next, nil
	}
	if cancelled(ctx, f) || transport.IsRefused(f.err) {
		return issued{}, f.err
	}
	reached, err := s.settle(f)
	s.renew.outcome(forgeapi.FamilyGitHub, s.instance, reached, f.status, outcomeText(f.class))
	return issued{}, err
}

// cancelled reports whether f is the caller's own cancel. A deadline is not
// one: under equal budgets a client's deadline is the source's bound, and a
// hanging GitHub must still re-arm the re-probe's wait.
func cancelled(ctx context.Context, f *failure) bool {
	return errors.Is(ctx.Err(), context.Canceled) && errors.Is(f.err, context.Canceled)
}

// retrying runs try under op's operation bound, and again after each failure
// no human can repair, up to the budget's retries ([AppSource.backOff]); each
// request inside try is sent once ([transport.Request.Credential]). It answers
// nil once a try succeeds, else GitHub's last answer: a pause the bound cannot
// hold is skipped, and a try the bound cuts short answers the try before it,
// so a context error reaches the caller only where ctx itself ended, or where
// the first try ran out the bound with no earlier answer to give.
func (s *AppSource) retrying(ctx context.Context, ep *transport.Conn, op string, try func(context.Context) *failure) *failure {
	bound, cancel := ep.Bound(transport.Call(ctx, op))
	defer cancel()
	var last *failure
	for attempt := range s.set.Budget.Retries + 1 {
		if attempt > 0 && !s.backOff(bound, op, attempt) {
			if ctx.Err() != nil {
				return &failure{err: ctx.Err()}
			}
			return last
		}
		f := try(bound)
		switch {
		case f == nil:
			return nil
		case last != nil && errors.Is(f.err, context.DeadlineExceeded) && ctx.Err() == nil:
			return last
		case f.class != failTransient || !retryable(f.err):
			return f
		}
		last = f
	}
	return last
}

// mintOnce resolves the installation where its ID is not remembered and asks
// GitHub for one token. A 404 from the token endpoint forgets a looked-up ID
// ([AppSource.forget]), which a reinstall changes.
func (s *AppSource) mintOnce(ctx context.Context, ep *transport.Conn, op string) (next issued, status int, f *failure) {
	id, f := s.installation(ctx, ep, op)
	if f != nil {
		return issued{}, 0, f
	}
	req := &transport.Request{
		Op: op, Method: http.MethodPost, Path: "/app/installations/" + strconv.FormatInt(id, 10) + "/access_tokens",
		Body: s.grant.body(), Answers: appAnswers, Credential: true,
	}
	sent := time.Now()
	resp, f := s.ask(ctx, ep, req)
	if f != nil {
		if f.status == http.StatusNotFound {
			s.mu.Lock()
			s.forget()
			s.mu.Unlock()
		}
		return issued{}, 0, f
	}
	answered := time.Now()
	const unreadMint = "GitHub answered the token request with no token or no future expiry"
	var a mintAnswer
	if err := transport.Decode(resp.Body, &a); err != nil {
		return issued{}, 0, undecoded(ctx, ep, req, resp, err, unreadMint)
	}
	if !a.Token.IsZero() {
		if expiry, err := time.Parse(time.RFC3339, a.ExpiresAt); err == nil && expiry.After(answered) {
			return issued{sent: sent, answered: answered, expiry: expiry, token: a.Token.Secret}, resp.Status, nil
		}
	}
	return issued{}, 0, malformed(ctx, ep, req, resp, unreadMint)
}

// mintAnswer is GitHub's answer to a token request.
type mintAnswer struct {
	Token     decodedSecret `json:"token"`
	ExpiresAt string        `json:"expires_at"`
}

// installation answers the installation ID, remembered or looked up.
func (s *AppSource) installation(ctx context.Context, ep *transport.Conn, op string) (int64, *failure) {
	if id, ok := s.known(); ok {
		return id, nil
	}
	req := s.install.lookup(op)
	resp, f := s.ask(ctx, ep, req)
	if f != nil {
		return 0, f
	}
	id, f := s.installationIn(ctx, ep, req, resp)
	if f != nil {
		return 0, f
	}
	s.mu.Lock()
	s.id = id
	s.mu.Unlock()
	return id, nil
}

// installationIn reads the ID out of a lookup's answer. An App that lists no
// installation, or more than one for [OnlyInstallation], needs a human to
// install it or to name one, so either is terminal.
func (s *AppSource) installationIn(ctx context.Context, ep *transport.Conn, req *transport.Request, resp *transport.Response) (int64, *failure) {
	if s.install.by != selectOnly {
		const noID = "GitHub answered the installation lookup with no installation ID"
		var one listed
		if err := transport.Decode(resp.Body, &one); err != nil {
			return 0, undecoded(ctx, ep, req, resp, err, noID)
		}
		if one.ID <= 0 {
			return 0, malformed(ctx, ep, req, resp, noID)
		}
		return one.ID, nil
	}
	const noList = "GitHub answered the installation list with no list"
	var list []listed
	if err := transport.Decode(resp.Body, &list); err != nil {
		return 0, undecoded(ctx, ep, req, resp, err, noList)
	}
	switch len(list) {
	case 0:
		return 0, terminal(ctx, ep, req, resp, forgeapi.KindNotFound, "the GitHub App has no installation: install it on the account the source serves")
	case 1:
		if list[0].ID <= 0 {
			return 0, malformed(ctx, ep, req, resp, "GitHub answered the installation list with no installation ID")
		}
		return list[0].ID, nil
	}
	if len(list) >= maxListedInstallations {
		return 0, terminal(ctx, ep, req, resp, forgeapi.KindNotFound,
			"the GitHub App has at least "+strconv.Itoa(len(list))+" installations, so OnlyInstallation names none; the first page lists "+accounts(list))
	}
	return 0, terminal(ctx, ep, req, resp, forgeapi.KindNotFound,
		"the GitHub App has "+strconv.Itoa(len(list))+" installations, so OnlyInstallation names none of "+accounts(list))
}

// ask sends one request and answers its 2xx response, or how it failed
// ([AppSource.unanswered] classifies a failure the connection mapped). The
// class turns on determinism, not on the status: GitHub answered, so an answer
// the transport will not retry is one a resend meets again, which on the token
// endpoint costs a credential for nothing. A body the transport would not read
// whole, one over its byte bound included, reaches [AppSource.unanswered]
// whatever the status, because the read runs before the status is weighed; the
// verdicts that answer's status and headers state on their own are read there.
func (s *AppSource) ask(ctx context.Context, ep *transport.Conn, req *transport.Request) (*transport.Response, *failure) {
	resp, err := ep.Do(ctx, req)
	if err != nil {
		return nil, s.unanswered(resp, err)
	}
	if resp.Status < http.StatusMultipleChoices {
		return resp, nil
	}
	return nil, s.refused(ctx, ep, req, resp)
}

// unanswered classifies a failure the connection mapped rather than this package,
// resp being the answer the exchange produced and nil where it produced none.
// A verdict that answer's status and headers state on their own stands whatever
// became of the body, as it does for a body the decode read whole: GitHub's
// throttle with the wait it asked for, then the refusals only a human repairs
// ([terminalStatus]). Holding one instead would resend a 429 inside its window,
// and leave a rejected key or a gone installation unreported. The hold is what
// is left: a 2xx, a 403 whose body was the only evidence, and any other status.
func (s *AppSource) unanswered(resp *transport.Response, err error) *failure {
	f := &failure{err: err}
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok {
		return f
	}
	f.status = fe.Status
	if fe.Status != 0 && resp != nil {
		transport.AnswerFigures(fe, resp, githublimit.Signal, githublimit.Pool)
		if limit := githublimit.Read(resp.Status, resp.Header, resp.Body); limit.Limited {
			if s.set.Counters.RateLimited != nil {
				s.set.Counters.RateLimited(forgeapi.FamilyGitHub)
			}
			fe.Secondary = limit.Secondary
			f.wait, f.class = limitWait(&limit, time.Now()), failLimited
			return f
		}
		if kind, why, byStatus := terminalStatus(resp.Status); byStatus {
			fe.Kind, fe.Code = kind, forgeapi.CodeReconnectRequired
			fe.Retryable = transport.Retryable(kind, resp.Status)
			fe.Message = why + ": " + fe.Message
			f.class = failEnded
			return f
		}
	}
	if fe.Status != 0 && !fe.Retryable {
		f.class = failRefused
	}
	return f
}

// refused classifies one of [appAnswers]. GitHub documents one description for
// a 422 from the token endpoint whatever its cause, "Validation failed, or the
// endpoint has been spammed", so no message text is matched there:
// https://docs.github.com/en/rest/apps/apps#create-an-installation-access-token-for-an-app
func (s *AppSource) refused(ctx context.Context, ep *transport.Conn, req *transport.Request, resp *transport.Response) *failure {
	said, unread := githublimit.Message(resp.Body)
	if limit := githublimit.Read(resp.Status, resp.Header, resp.Body); limit.Limited {
		if s.set.Counters.RateLimited != nil {
			s.set.Counters.RateLimited(forgeapi.FamilyGitHub)
		}
		fe := answered(ctx, ep, req, resp, "", forgeapi.KindRateLimited, joined("GitHub rate-limited the App's request", said))
		fe.Secondary = limit.Secondary
		return &failure{err: fe, wait: limitWait(&limit, time.Now()), status: resp.Status, class: failLimited}
	}
	if resp.Status == http.StatusForbidden && unread {
		fe := answered(ctx, ep, req, resp, forgeapi.CodeValidation, forgeapi.KindUpstream,
			"GitHub refused the App with a body the decode refused, so whether it is a rate limit or a missing permission is unknown")
		return &failure{err: fe, status: resp.Status, class: failRefused}
	}
	kind, why, byStatus := terminalStatus(resp.Status)
	if !byStatus {
		// Only a 403 reaches here: [appAnswers] bounds this function's statuses,
		// a 429 is limited above, and the rest terminalStatus reads.
		kind, why = forgeapi.KindForbidden, "GitHub refused the App: the installation is suspended or lacks a permission the grant asks for"
	}
	return terminal(ctx, ep, req, resp, kind, joined(why, said))
}

// terminalStatus is the refusal a status states by itself, one only a human can
// repair on GitHub or on the host, byStatus being false where the status states
// no such refusal: a 403, whose body is the only evidence of whether it is a
// secondary rate limit or a missing permission, a 429, which the rate-limit arms
// read, and every other status.
func terminalStatus(status int) (kind forgeapi.ErrorKind, why string, byStatus bool) {
	switch status {
	case http.StatusUnauthorized:
		return forgeapi.KindUnauthorized, "GitHub rejected the App JWT: the key is not this App's, or this host's clock is beyond GitHub's skew limit", true
	case http.StatusNotFound:
		return forgeapi.KindNotFound, "GitHub found no installation of the App for the source's selector", true
	case http.StatusUnprocessableEntity:
		return forgeapi.KindUpstream, "GitHub refused the request as invalid: the grant's repositories or permissions are the likely cause", true
	}
	return forgeapi.KindUnknown, "", false
}

// terminal is a refusal only a human can repair, on GitHub or on the host.
func terminal(ctx context.Context, ep *transport.Conn, req *transport.Request, resp *transport.Response, kind forgeapi.ErrorKind, message string) *failure {
	fe := answered(ctx, ep, req, resp, forgeapi.CodeReconnectRequired, kind, message)
	return &failure{err: fe, status: resp.Status, class: failEnded}
}

// undecoded is a 2xx answer whose body did not decode, err being why. A body
// the decode refused ([transport.DecodeRefused]) is refused again on a resend,
// which on the token endpoint mints a second token, so it is neither retried
// nor sent again before the refusal's wait; any other is [malformed], with
// message.
func undecoded(ctx context.Context, ep *transport.Conn, req *transport.Request, resp *transport.Response, err error, message string) *failure {
	if !transport.DecodeRefused(err) {
		return malformed(ctx, ep, req, resp, message)
	}
	fe := answered(ctx, ep, req, resp, forgeapi.CodeValidation, forgeapi.KindUpstream,
		"GitHub answered the App's request with a body the decode refused, such as one repeating a member, which a resend would meet again")
	return &failure{err: fe, status: resp.Status, class: failRefused}
}

// malformed is a 2xx answer this package cannot read, which costs one more
// request and no human can repair.
func malformed(ctx context.Context, ep *transport.Conn, req *transport.Request, resp *transport.Response, message string) *failure {
	fe := answered(ctx, ep, req, resp, forgeapi.CodeValidation, forgeapi.KindTransient, message)
	return &failure{err: fe, status: resp.Status}
}

// answered is every failure the mint reaches on resp, GitHub's answer: it carries
// that answer's status and its figures as the github client reads them, which the
// source's own connection does not, since its governor must hold no mint. [ask]
// reads the same figures onto a failure the connection mapped.
func answered(ctx context.Context, ep *transport.Conn, req *transport.Request, resp *transport.Response, code string, kind forgeapi.ErrorKind, message string) *forgeapi.Error {
	fe := ep.Fail(ctx, req.Op, transport.REST(req.Method), resp, code, kind, message)
	transport.AnswerFigures(fe, resp, githublimit.Signal, githublimit.Pool)
	return fe
}

// settle applies a failure to the source's standing and answers the error the
// caller returns, with the state it reached. A limit's or a refused answer's
// error carries the wait in force, which an earlier, longer hold may
// exceed. A failure that is not terminal while a terminal refusal stands
// re-arms the re-probe's current wait, so a GitHub outage does not turn every
// call into a re-probe.
func (s *AppSource) settle(f *failure) (forgeapi.CredState, error) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if f.class != failEnded && s.ended != nil {
		s.extend(&hold{until: now.Add(doubling(reprobeFirst, reprobeCeiling, max(s.endedN-1, 0)))})
	}
	switch f.class {
	case failEnded:
		fe, _ := errors.AsType[*forgeapi.Error](f.err)
		s.ended = copyOf(fe)
		s.extend(&hold{until: now.Add(doubling(reprobeFirst, reprobeCeiling, s.endedN))})
		s.endedN++
	case failLimited:
		wait := f.wait
		if wait <= 0 {
			wait = doubling(limitFirst, limitCeiling, s.limitN)
			s.limitN++
		}
		s.wake(f, now, f.hold(now.Add(wait), forgeapi.KindRateLimited,
			"GitHub rate-limited the App source, so it sends nothing until the wait GitHub asked for has passed"))
	case failRefused:
		s.wake(f, now, f.hold(now.Add(doubling(limitFirst, limitCeiling, s.refusedN)), forgeapi.KindUpstream,
			"GitHub answered the App's request with an answer a resend would meet again, so it waits before sending again"))
		s.refusedN++
	}
	if s.ended != nil {
		return forgeapi.CredReconnectRequired, f.err
	}
	return forgeapi.CredRefreshDue, f.err
}

// hold is the wait f starts until that instant, answering kind and message with
// the code, status and figures of the answer that started it, as f's own error
// did: a call the hold answers carries the same machine-readable cause as the
// call that installed it, since nothing about that cause changed.
func (f *failure) hold(until time.Time, kind forgeapi.ErrorKind, message string) *hold {
	h := &hold{until: until, kind: kind, message: message, status: f.status}
	if fe, ok := errors.AsType[*forgeapi.Error](f.err); ok {
		h.code, h.pool, h.remaining, h.reset, h.secondary = fe.Code, fe.Pool, fe.Remaining, fe.Reset, fe.Secondary
	}
	return h
}

// wake extends the hold to h and states the wait in force on f's error. It
// runs under s.mu.
func (s *AppSource) wake(f *failure, now time.Time, h *hold) {
	s.extend(h)
	if fe, ok := errors.AsType[*forgeapi.Error](f.err); ok {
		fe.RetryAfter = s.wait.until.Sub(now)
	}
}

// outcomeText is a failed mint's log line, which never quotes GitHub.
func outcomeText(class failClass) string {
	switch class {
	case failEnded:
		return "GitHub refused the App's request terminally"
	case failLimited:
		return "GitHub rate-limited the App's request"
	case failRefused:
		return "GitHub answered the App's request with an answer a resend would meet again"
	}
	return "the mint failed"
}

// limitWait is the wait a rate limit states: Retry-After, else the window's
// reset where the remaining budget is zero, capped at an hour; zero where it
// states neither. A reset already passed, or a Retry-After of 0, also answers
// zero: only host clock skew or the window's last second produces one, and the
// header-less schedule keeps a skewed host from resending into the limit.
func limitWait(limit *githublimit.Limit, now time.Time) time.Duration {
	if limit.RetryAfter > 0 {
		return min(limit.RetryAfter, statedCeiling)
	}
	if limit.Remaining != 0 || limit.Reset.IsZero() {
		return 0
	}
	return min(max(limit.Reset.Sub(now), 0), statedCeiling)
}

// joined is the package's own reason followed by GitHub's.
func joined(why, said string) string {
	if said == "" {
		return why
	}
	return why + ": " + said
}

// retryable reports whether another attempt of a failed mint may succeed.
func retryable(err error) bool {
	fe, ok := errors.AsType[*forgeapi.Error](err)
	return ok && fe.Retryable
}

// backOff waits before the attempt-th try, doubling from retryBase, and
// reports whether the try may be sent: not where ctx's deadline cannot hold
// the wait, nor where ctx ends during it.
func (s *AppSource) backOff(ctx context.Context, op string, attempt int) bool {
	wait := retryBase << (attempt - 1)
	if !transport.WaitFits(ctx, wait) {
		return false
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		return false
	}
	if s.set.Counters.Retried != nil {
		s.set.Counters.Retried(forgeapi.FamilyGitHub, op)
	}
	return true
}

package creds

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/observe"
	"github.com/cplieger/forgeapi/v3/internal/transport"
	"github.com/cplieger/go/masked"
)

// The waits an App source keeps between requests to GitHub.
const (
	// replicationDelay is how long a fresh installation token may be refused
	// before GitHub's replicas know it; GitHub's own SDK retries a 401 inside
	// it (octokit auth-app, sendRequestWithRetries):
	// https://github.com/octokit/auth-app.js/blob/main/src/hook.ts
	replicationDelay = 5 * time.Second
	// earlyRejection is how young a refused token must be for a fresh mint to
	// be unlikely to cure the refusal, so the source waits instead of minting.
	earlyRejection = time.Minute
	// reprobeFirst and reprobeCeiling bound the wait after a refusal only a
	// person repairs, or an early rejection, doubling from the first to the
	// ceiling, so a fix made on GitHub is found without hammering it.
	reprobeFirst   = 5 * time.Minute
	reprobeCeiling = time.Hour
	// limitFirst and limitCeiling bound the wait after a rate limit that
	// states none, or an answer a resend would meet again, doubling per
	// consecutive one, as GitHub's REST best practices ask:
	// https://docs.github.com/en/rest/using-the-rest-api/best-practices-for-using-the-rest-api#handle-rate-limit-errors-appropriately
	limitFirst   = time.Minute
	limitCeiling = 15 * time.Minute
	// statedCeiling bounds a wait GitHub states, an hour being the primary
	// limit's own window, so a malformed header cannot park the source longer.
	statedCeiling = time.Hour
	// retryBase is the ceiling of the first pause before a mint the
	// transport did not send is tried again; [transport.BackOff] doubles and
	// jitters it.
	retryBase = time.Second
)

const (
	opResolve = "Resolve"
	opMint    = "Mint"
	opRevoke  = "Revoke"
)

// AppSourceConfig is what only an App source has: which installation, and
// what its tokens may do. A zero Grant is refused: a consumer names the
// permissions it needs, or asks for [FullGrant] explicitly.
type AppSourceConfig struct {
	Installation Installation
	Grant        AppGrant
}

// InstallationToken is one minted installation token, the instant GitHub
// says it expires, and the grant GitHub says it carries, which may be
// narrower than the one asked for.
type InstallationToken struct {
	Expiry time.Time
	Token  masked.Secret
	// Permissions maps each permission the token holds to its level.
	Permissions map[string]string
	// SingleFile is the one file a single-file permission reaches, empty
	// where it reaches none or several.
	SingleFile string
	// Repositories are the full names, owner/repo, of the repositories
	// GitHub listed for the token: those the grant named.
	Repositories []string
	// SingleFilePaths are the files a single-file permission reaches.
	SingleFilePaths []string
	// RepositorySelection is whether the token reaches every repository the
	// installation can.
	RepositorySelection RepositorySelection
	// HasMultipleSingleFiles is GitHub's has_multiple_single_files, false on
	// a GitHub Enterprise Server, whose answer documents no such member.
	HasMultipleSingleFiles bool
}

// RepositorySelection is which of the installation's repositories GitHub
// says a minted token reaches.
type RepositorySelection int

// The RepositorySelection members.
const (
	// RepositoriesUnknown is an answer naming neither selection.
	RepositoriesUnknown RepositorySelection = iota
	// RepositoriesAll is every repository the installation can reach.
	RepositoriesAll
	// RepositoriesSelected is only some of them.
	RepositoriesSelected
)

// String is GitHub's spelling, "all" or "selected", or "unknown".
func (r RepositorySelection) String() string {
	switch r {
	case RepositoriesAll:
		return "all"
	case RepositoriesSelected:
		return "selected"
	case RepositoriesUnknown:
	}
	return "unknown"
}

// answeredGrant is an [InstallationToken]'s grant, as a mint's answer read.
type answeredGrant struct {
	permissions         map[string]string
	singleFile          string
	repositories        []string
	singleFilePaths     []string
	selection           RepositorySelection
	multipleSingleFiles bool
}

// AppSource is the [forgeapi.CredentialSource] of one GitHub App installation
// for its life, and a [forgeapi.Acquirer]: it mints on first use and until the
// refresh lead before expiry, one call minting while the others wait, and is
// safe for concurrent use. A mint that may have reached GitHub is not sent
// again in its call. A refusal only a person repairs holds 5 minutes doubling
// to an hour, a rate limit its wait, an answer a resend would meet again a
// minute doubling to 15; a lookup finding another installation after a 404
// ends the source with [forgeapi.CodeCredentialChanged].
type AppSource struct {
	gate        chan struct{}
	core        *transport.Conn
	key         *AppKey
	instance    string
	issuer      string
	destination string
	conn        forgeapi.Connection
	opts        []forgeapi.Option
	grant       AppGrant
	install     Installation
	cached      mintedToken
	revoking    mintedToken
	want        forgeapi.Destination
	wait        hold
	endedBy     transport.Failure
	refusedN    int
	id          int64
	app         int64
	endedN      int
	limitN      int
	// tried is when a mint for Token last brought no token and no wait of its
	// own, zero since one brought a token.
	tried       time.Time
	discardN    int
	mu          sync.Mutex
	grantDigest [32]byte
	ended       bool
	changed     bool
	relook      bool
	minting     bool
	enterprise  bool
}

var (
	_ forgeapi.CredentialSource = (*AppSource)(nil)
	_ forgeapi.BoundSource      = (*AppSource)(nil)
	_ forgeapi.Acquirer         = (*AppSource)(nil)
	_ forgeapi.Discarder        = (*AppSource)(nil)
)

// mintedToken is one minted token. Its lifetime is measured from sent, the instant
// its request was sent, because GitHub states its expiry and no issue time;
// its age, for a 401 that soon after the mint, from answered.
type mintedToken struct {
	sent     time.Time
	answered time.Time
	expiry   time.Time
	token    masked.Secret
	grant    answeredGrant
	status   int
}

// hold is the instant before which the source sends nothing, and the refusal
// a call answers until then: the one the answer that installed it carried.
type hold struct {
	until   time.Time
	refusal transport.Failure
}

// NewAppSource builds the source of cfg's installation for conn under opts,
// sending nothing; its Destination is [forgeapi.DestinationOf]. A nil key
// answers [forgeapi.CodeAppKeyInvalid], a conn setting Credential or Anonymous
// [forgeapi.CodeConnectionInvalid], a config it cannot send
// [forgeapi.CodeAppGrantInvalid], and a conn [forgeapi.Open] refuses under an
// App credential Open's refusal, a plaintext base [forgeapi.CodePlaintextRefused].
func NewAppSource(conn forgeapi.Connection, key *AppKey, cfg AppSourceConfig, opts ...forgeapi.Option) (*AppSource, error) {
	switch {
	case key == nil || key.issuer == "":
		return nil, appKeyInvalid("the App source has no App key")
	case conn.Credential != nil || conn.Anonymous:
		return nil, link.ErrorOf(transport.Local(forgeapi.CodeConnectionInvalid, "a credential's own connection sets neither Credential nor Anonymous"))
	}
	if err := cfg.Installation.check(); err != nil {
		return nil, err
	}
	grant, err := cfg.Grant.checked()
	if err != nil {
		return nil, err
	}
	err = link.AppConnection(conn, opts)
	if err != nil {
		return nil, err
	}
	want, err := forgeapi.DestinationOf(conn, opts...)
	if err != nil {
		return nil, err
	}
	err = key.serves(want)
	if err != nil {
		return nil, err
	}
	err = enterpriseCheck(&cfg.Installation, &grant, want.Web())
	if err != nil {
		return nil, err
	}
	core, err := link.Core(conn, opts, appCredential{key: key, app: key.app}, link.CoreAPI)
	if err != nil {
		return nil, err
	}
	sum := want.Digest()
	s := &AppSource{
		core: core, gate: make(chan struct{}, 1), want: want, install: cfg.Installation,
		instance: want.Web(), grant: grant, id: cfg.Installation.id, conn: conn, opts: slices.Clone(opts),
		enterprise: cfg.Installation.by == selectEnterprise, issuer: key.issuer, app: key.app, key: key,
		destination: string(sum[:]), grantDigest: digestGrant(cfg.Installation, grant),
	}
	runtime.AddCleanup(s, (*transport.Conn).Close, core)
	return s, nil
}

// Token answers the cached installation token, minting one first where none
// is cached or the cached one is inside the refresh lead. A mint that fails
// hands the cached token over while it has not expired, and fails the call
// once it has; a waiter fails with its own context's error.
func (s *AppSource) Token(ctx context.Context) (string, error) {
	t, err := s.token(ctx)
	return t.token.Reveal(), err
}

// Acquire answers Token's token with its facts: the installation, fixed for
// the source's life, the App where it is known, whether the grant is whole,
// and an identity over the issuer, the installation, the selector and grant,
// and the destination, the same on every acquisition.
func (s *AppSource) Acquire(ctx context.Context) (forgeapi.Acquisition, error) {
	if link.Peeked(ctx) {
		// The installation, once known, holds for the source's life.
		if _, ok := s.known(); ok {
			return newAcquisition(masked.Secret{}, s.facts()), nil
		}
		return nil, nil
	}
	t, err := s.token(ctx)
	if err != nil {
		return nil, err
	}
	acq := newAcquisition(t.token, s.facts())
	acq.app = s.core
	return acq, nil
}

// facts are an acquisition's facts. The grant is whole where the source
// names no repository, so the token reaches every repository the
// installation does, whatever repository_selection GitHub answers for the
// installation.
func (s *AppSource) facts() forgeapi.SourceFacts {
	s.mu.Lock()
	defer s.mu.Unlock()
	return forgeapi.SourceFacts{
		Identity:     appIdentity(s.issuer, s.id, s.grantDigest, s.destination),
		Destination:  s.destination,
		Installation: s.id,
		App:          s.app,
		WholeGrant:   len(s.grant.Repositories) == 0 && len(s.grant.RepositoryIDs) == 0,
	}
}

// token answers the cached token or a new one. A stored key's row is read
// before either is answered, so an App the app removed or replaced ends at its
// next call, whatever its last token is still good for. While the cached token
// is due but has not expired, a caller waits at most goodWait for the next one,
// and a mint that brought none is not tried again for refreshRetry.
func (s *AppSource) token(ctx context.Context) (mintedToken, error) {
	var b observe.Batch
	defer b.Deliver()
	ctx = observe.With(ctx, &b)
	if err := s.key.stands(ctx, opToken); err != nil {
		return mintedToken{}, err
	}
	now := time.Now()
	if t, ok := s.handOut(now); ok {
		return t, nil
	}
	waiting := ctx
	if t, err := s.unexpired(now, errNoToken); err == nil {
		if s.triedLately(now) {
			return t, nil
		}
		var stop context.CancelFunc
		waiting, stop = context.WithTimeout(ctx, time.Duration(goodWait.Load()))
		defer stop()
	}
	if err := s.take(waiting); err != nil {
		if ctx.Err() != nil {
			return mintedToken{}, err
		}
		return s.instead(ctx, err)
	}
	defer s.give()
	if err := s.key.stands(ctx, opToken); err != nil {
		return mintedToken{}, err
	}
	return s.current(ctx, waiting, &b)
}

// errNoToken stands for no cached token that has not expired.
var errNoToken = errors.New("creds: no installation token is good")

// triedLately reports whether such a mint is less than refreshRetry old.
func (s *AppSource) triedLately(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.tried.IsZero() && now.Sub(s.tried) < time.Duration(refreshRetry.Load())
}

// instead answers a caller that got no new token for err: the cached one
// while it has not expired and the App's stored key stands. A failure that set
// no wait of its own holds the next try off for refreshRetry.
func (s *AppSource) instead(ctx context.Context, err error) (mintedToken, error) {
	if gone := s.key.stands(ctx, opToken); gone != nil {
		return mintedToken{}, gone
	}
	now := time.Now()
	s.mu.Lock()
	if !now.Before(s.wait.until) {
		s.tried = now
	}
	s.mu.Unlock()
	return s.unexpired(now, err)
}

// takeStanding is take, refusing where the App's stored key ended while the
// caller waited: no hold or cached token answers for an App that is gone.
func (s *AppSource) takeStanding(ctx context.Context, op string) error {
	if err := s.take(ctx); err != nil {
		return err
	}
	if err := s.key.stands(ctx, op); err != nil {
		s.give()
		return err
	}
	return nil
}

// current is token for the source's one minter, whose mint ends with waiting:
// a token it cut off costs nothing.
func (s *AppSource) current(ctx, waiting context.Context, b *observe.Batch) (mintedToken, error) {
	now := time.Now()
	if t, ok := s.handOut(now); ok {
		return t, nil
	}
	if err := s.held(opToken, now); err != nil {
		return s.unexpired(now, err)
	}
	if t, err := s.unexpired(now, errNoToken); err == nil && s.triedLately(now) {
		return t, nil
	}
	next, err := s.renew(waiting, b, opToken)
	if err != nil {
		return s.instead(ctx, err)
	}
	if gone := s.key.stands(ctx, opToken); gone != nil {
		return mintedToken{}, gone
	}
	s.mu.Lock()
	s.cached, s.tried = next, time.Time{}
	s.mu.Unlock()
	return next, nil
}

// Kind is [forgeapi.CredKindAppInstallation].
func (*AppSource) Kind() forgeapi.CredKind { return forgeapi.CredKindAppInstallation }

// State answers where the source sits without sending anything: reconnect
// required after a refusal only a person repairs until a mint succeeds, valid
// while the cached token is outside the refresh lead, refreshing while a call
// mints, and refresh-due otherwise, a source that has minted nothing yet
// included. Where the App's key is stored it first reads the row, as
// [StoredSource.State] does.
func (s *AppSource) State() forgeapi.CredState {
	if state := s.key.state(); state != forgeapi.CredValid {
		return state
	}
	return s.sourceState()
}

// sourceState is State without the App's stored key.
func (s *AppSource) sourceState() forgeapi.CredState {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.ended:
		return forgeapi.CredReconnectRequired
	case !s.cached.token.IsZero() && s.cached.fresh(time.Now()):
		return forgeapi.CredValid
	case s.minting:
		return forgeapi.CredRefreshing
	}
	return forgeapi.CredRefreshDue
}

// Destination is DestinationOf the connection the source was built for.
func (s *AppSource) Destination() forgeapi.Destination { return s.want }

// Resolve answers the installation's ID, looking it up on the first call and
// from memory after, so a consumer can build a client that needs the ID
// before any token exists. An [InstallationByID] source answers its own and
// sends nothing. A source a reinstall ended answers its
// [forgeapi.CodeCredentialChanged] with nothing sent.
func (s *AppSource) Resolve(ctx context.Context) (int64, error) {
	var b observe.Batch
	defer b.Deliver()
	ctx = observe.With(ctx, &b)
	if err := s.key.stands(ctx, opResolve); err != nil {
		return 0, err
	}
	if id, ok := s.known(); ok {
		return id, nil
	}
	if err := s.takeStanding(ctx, opResolve); err != nil {
		return 0, err
	}
	defer s.give()
	if id, ok := s.known(); ok {
		return id, nil
	}
	if err := s.held(opResolve, time.Now()); err != nil {
		return 0, err
	}
	call, cancel := s.bound(ctx, &b, opResolve)
	defer cancel()
	id, f := s.installation(call, opResolve)
	if f != nil {
		_, err := s.settle(f)
		return 0, err
	}
	return id, nil
}

// Mint always mints a new token and answers it with its expiry, for handing
// to a process that reads its token once. It does not replace the cached
// token. It fails at once, sending nothing, where Token would: during a
// refusal's or a rate limit's hold.
func (s *AppSource) Mint(ctx context.Context) (InstallationToken, error) {
	var b observe.Batch
	defer b.Deliver()
	ctx = observe.With(ctx, &b)
	if err := s.takeStanding(ctx, opMint); err != nil {
		return InstallationToken{}, err
	}
	defer s.give()
	if err := s.held(opMint, time.Now()); err != nil {
		return InstallationToken{}, err
	}
	next, err := s.renew(ctx, &b, opMint)
	if gone := s.key.stands(ctx, opMint); gone != nil {
		return InstallationToken{}, gone
	}
	if err != nil {
		return InstallationToken{}, err
	}
	g := next.grant
	return InstallationToken{
		Token: next.token, Expiry: next.expiry, Permissions: g.permissions, RepositorySelection: g.selection,
		Repositories: g.repositories, SingleFile: g.singleFile, HasMultipleSingleFiles: g.multipleSingleFiles,
		SingleFilePaths: g.singleFilePaths,
	}, nil
}

// Revoke ends the cached token at GitHub with DELETE /installation/token,
// sent once, and drops it from the cache once the request may have left,
// whatever the answer, so the next Token mints afresh. A revoke that sent
// nothing, deferred by a hold or refused before its send, keeps the token
// cached for a retry, unless [AppSource.Discard] dropped it before the send. It
// answers nil on GitHub's 204, and on a 401, the token having ended already;
// with no cached token it sends nothing and answers nil.
// A token [AppSource.Mint] handed out is not the cached one and is not ended.
// It does not read a stored key's row, so an App's last token can be ended
// after its row is gone.
func (s *AppSource) Revoke(ctx context.Context) error {
	var b observe.Batch
	defer b.Deliver()
	if err := s.take(ctx); err != nil {
		return err
	}
	defer s.give()
	s.mu.Lock()
	cached, id := s.cached, s.id
	s.cached, s.revoking = mintedToken{}, cached
	s.mu.Unlock()
	if cached.token.IsZero() {
		return nil
	}
	core, err := link.Core(s.conn, s.opts, revokeCredential{token: cached.token, installation: id}, link.CoreAPI)
	if err != nil {
		s.revoked(true)
		return err
	}
	defer core.Close()
	call, cancel := s.bound(ctx, &b, opRevoke)
	defer cancel()
	call, watch := transport.WatchUnsent(call, func() {
		// A written revoke may have ended the token, so a 401 to it from here
		// on is not Discard's to hold against the source.
		s.mu.Lock()
		s.revoking = mintedToken{}
		s.mu.Unlock()
	})
	_, err = core.Do(call, &transport.Request{
		Op: opRevoke, Method: http.MethodDelete, Path: "/installation/token", Answers: []int{http.StatusUnauthorized},
		Exchange: transport.ExchangeMint, Replay: transport.ReplayNone, NoRedirect: true,
	})
	fe, ok := errors.AsType[*transport.Failure](err)
	s.revoked(ok && fe.Dispatch == transport.DispatchUnsent || !ok && watch.Ended())
	if ok {
		return link.ErrorOf(asSource(fe))
	}
	return err
}

// revoked ends a revoke's claim on the token it lifted from the cache,
// caching it again only where the revoke sent nothing and Discard left it.
func (s *AppSource) revoked(unsent bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if unsent {
		s.cached = s.revoking
	}
	s.revoking = mintedToken{}
}

// Discard is told of a token GitHub answered 401 to: the cached one, or the
// one a waiting revoke lifted. That token minted under 5 seconds earlier is
// kept and Discard answers true: the 401 is GitHub's replication delay, so the
// caller resends. Otherwise Discard drops it and answers false, and the next
// Token mints; but a token dropped under a minute after its mint makes Token
// and Mint fail at once with [forgeapi.KindUnauthorized] for 5 minutes,
// doubling to an hour per further early drop, until a token is handed out
// past its first minute. Any other token answers false.
func (s *AppSource) Discard(token string) (retry bool) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if token == "" {
		return false
	}
	t, secret := &s.cached, masked.NewSecret(token)
	if !secret.Equal(t.token) {
		t = &s.revoking
	}
	if !secret.Equal(t.token) {
		return false
	}
	age := now.Sub(t.answered)
	if age < replicationDelay {
		return true
	}
	if age < earlyRejection {
		s.extend(&hold{
			until:   now.Add(doubling(reprobeFirst, reprobeCeiling, s.discardN)),
			refusal: appRefusal("", codes.KindUnauthorized, heard{}, textEarlyRejection),
		})
		s.discardN++
	}
	*t = mintedToken{}
	return false
}

// take makes the caller the source's one minter, waiting no longer than ctx
// allows.
func (s *AppSource) take(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case s.gate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *AppSource) give() { <-s.gate }

// fresh is the stored rule's fresh of t, issued when its mint was sent.
func (t *mintedToken) fresh(now time.Time) bool {
	return fresh(&Record{Issued: t.sent, Expiry: t.expiry}, now)
}

// handOut answers the cached token while it is outside the refresh lead.
func (s *AppSource) handOut(now time.Time) (mintedToken, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cached.token.IsZero() || !s.cached.fresh(now) {
		return mintedToken{}, false
	}
	s.settled(now)
	return s.cached, true
}

// unexpired answers the cached token in place of err while it has not
// expired.
func (s *AppSource) unexpired(now time.Time, err error) (mintedToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cached.token.IsZero() || !now.Before(s.cached.expiry) {
		return mintedToken{}, err
	}
	s.settled(now)
	return s.cached, nil
}

// settled ends the wait early drops build up once the cached token is handed
// out past its first minute, which no early rejection followed. It runs
// under s.mu.
func (s *AppSource) settled(now time.Time) {
	if now.Sub(s.cached.answered) >= earlyRejection {
		s.discardN = 0
	}
}

// narrowedEnterprise reports whether the installation is an enterprise one
// and the grant is not [FullGrant]: GitHub documents that an enterprise
// installation's token "cannot be scoped down using the permissions
// parameter":
// https://docs.github.com/en/enterprise-cloud@latest/rest/apps/apps#create-an-installation-access-token-for-an-app
func (s *AppSource) narrowedEnterprise() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enterprise && !s.grant.full
}

// enterpriseCheck refuses an [InstallationOfEnterprise] on a GitHub
// Enterprise Server, which documents no enterprise lookup, and one beside a
// grant that is not [FullGrant].
func enterpriseCheck(in *Installation, grant *AppGrant, web string) error {
	if in.by != selectEnterprise {
		return nil
	}
	if u, err := url.Parse(web); err != nil || githubwire.IsEnterpriseServer(u) {
		return grantInvalid("GitHub Enterprise Server has no enterprise installation lookup")
	}
	if !grant.full {
		return grantInvalid("an enterprise installation's token is not narrowed: use FullGrant")
	}
	return nil
}

func (s *AppSource) known() (int64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.id, s.id != 0 && !s.changed
}

// held answers the refusal in force before the hold's instant, a refusal
// only a person repairs while one stands, with the time left, and nil once
// that instant has passed. A reinstall's refusal never passes. Each is the
// stored answer whole, its status and figures, under op.
func (s *AppSource) held(op string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.changed {
		f := s.endedBy
		f.Op = op
		return link.ErrorOf(&f)
	}
	if !now.Before(s.wait.until) {
		return nil
	}
	f := s.wait.refusal
	if s.ended {
		f = s.endedBy
	}
	f.Op, f.RetryAfter = op, s.wait.until.Sub(now)
	return link.ErrorOf(&f)
}

// extend moves the hold to h where h ends later, so no wait shortens
// another. It runs under s.mu.
func (s *AppSource) extend(h *hold) {
	if h.until.After(s.wait.until) {
		s.wait = *h
	}
}

// doubling is first doubled step times, capped at ceiling.
func doubling(first, ceiling time.Duration, step int) time.Duration {
	wait := first
	for range step {
		if wait >= ceiling/2 {
			return ceiling
		}
		wait *= 2
	}
	return min(wait, ceiling)
}

// appCredential is the App core's credential: a JWT signed afresh for each
// attempt, charged to the App's own quota where its issuer is the numeric
// App ID.
type appCredential struct {
	key *AppKey
	app int64
}

var _ transport.Accounted = appCredential{}

func (c appCredential) Token(ctx context.Context) (transport.Acquired, error) {
	jwt, err := c.key.sign(ctx, opJWT)
	if err != nil {
		if ctx.Err() != nil {
			return transport.Acquired{}, err
		}
		f := transport.Failure{
			Op: opJWT, Family: transport.ProductGitHub, Source: true, Kind: codes.KindTransient, Retryable: true,
			Message: transport.Own(textSignFailed),
		}
		if stored, ok := errors.AsType[*transport.Failure](err); ok {
			f.Code, f.Message = forgeapi.CodeStoreFailed, transport.Own(textStoreFailed)
			if !stored.Retryable {
				f.Code, f.Kind, f.Retryable, f.Message = forgeapi.CodeReconnectRequired, codes.KindUnauthorized, false, transport.Own(textAppGone)
			}
		}
		return transport.Acquired{}, &transport.SourceRefusal{Refusal: signRefusal(err), Failure: f}
	}
	return transport.Acquired{Token: jwt}, nil
}

func (appCredential) Ready() bool { return true }

func (c appCredential) Account() (kind transport.QuotaKind, id int64) {
	if c.app > 0 {
		return transport.QuotaApp, c.app
	}
	return transport.QuotaPending, 0
}

// revokeCredential is the credential of one revoke: the token it ends, charged
// to its installation's quota where the installation is known.
type revokeCredential struct {
	token        masked.Secret
	installation int64
}

var _ transport.Accounted = revokeCredential{}

func (c revokeCredential) Token(context.Context) (transport.Acquired, error) {
	return transport.Acquired{Token: c.token}, nil
}

func (revokeCredential) Ready() bool { return true }

func (c revokeCredential) Account() (kind transport.QuotaKind, id int64) {
	if c.installation > 0 {
		return transport.QuotaInstallation, c.installation
	}
	return transport.QuotaPending, 0
}

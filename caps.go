package forgeapi

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// Support is a three-valued answer to "can this be done here?".
//
// The zero value is SupportUnknown, deliberately: an unpopulated field or a
// missing map key must read as an honest unknown rather than as a wrong green. A
// bool cannot carry this shape, because it has one value for "no" and for "could
// not see", and the two need different treatment at a control the user is about
// to click.
type Support int

// The Support members.
const (
	// SupportUnknown is the zero value: nothing answered, so a consumer
	// renders a disabled control WITH its reason, visibly different from a
	// control that is absent.
	SupportUnknown Support = iota
	// SupportYes means an evidence source said the capability is available.
	SupportYes
	// SupportNo means an evidence source said it is not.
	SupportNo
)

// String returns the member's wire spelling: "unknown", "yes" or "no". Every
// Support-typed field crosses a consumer's wire in this spelling and never as a
// JSON boolean, so a field that could not be read arrives as unknown rather than
// as disarmed.
func (s Support) String() string {
	return nameOf([]string{nameUnknown, "yes", "no"}, s)
}

var _ fmt.Stringer = Support(0)

// ConnectionCap names one thing a connection may be able to do, whoever is
// asking. Each scope has its own key type, so a key asked of another scope
// does not compile.
type ConnectionCap string

// The connection capabilities, which [ConnectionCapabilities] lists.
const (
	// CapRerunChecks sits behind RerunFailedChecks and RerunFailedRun: an
	// instance too old to serve a re-run verb, a Gitea before 1.26 or a
	// Forgejo before 17, reports it no, and one whose evidence is unreadable
	// reports it unknown, with its evidence. On Gitea and Forgejo the evidence
	// is the version alone: a recognized build past a release's tag is checked
	// against that release, and a version it cannot place, none read or an
	// unreleased build of the release that first serves the route, answers
	// unknown.
	CapRerunChecks ConnectionCap = "rerun_checks"
	// CapPacing is whether the product publishes the secondary limits
	// [ConnectionCaps.Pacing] carries. github.com answers yes, an Enterprise
	// Server unknown, its administrator setting them, and GitLab, Gitea and
	// Forgejo no. Set a cap only from a yes.
	CapPacing ConnectionCap = "pacing"
	// CapLockIssues sits behind LockIssue and UnlockIssue: yes on GitHub and
	// GitLab; on Gitea and Forgejo what the version answers, as
	// [CapRerunChecks] states: no on a Gitea before 1.24 or a Forgejo before
	// 17, which have no lock route. A verdict short of yes is refused before
	// any write.
	CapLockIssues ConnectionCap = "lock_issues"
)

// Field names one field an operation's answer may or may not carry on this
// product at this version. Each key lands with the operation whose answer it
// describes.
type Field string

// The fields, which [Fields] lists.
const (
	// FieldRunCreatedAt is whether a run's [Run.CreatedAt] arrives, which a
	// [WithSince] bound reads: no on Gitea before 28, whose run record
	// carries no created_at, yes on every other product.
	FieldRunCreatedAt Field = "run_created_at"
	// FieldRunWaitingOn is whether a run held for a person reads
	// [RunWaiting] with its [Run.WaitingOn]: no on Gitea, whose run record
	// tells a run held for approval from one held by a concurrency group
	// nowhere, so such a run reads [RunQueued]; yes on every other product.
	FieldRunWaitingOn Field = "run_waiting_on"
	// FieldMyPRsHead is whether [Client.ListMyPRs] fills each row's head
	// commit and [ActionState]: yes on GitHub, whose search rows carry the
	// documents' selection; no on GitLab, whose list rows carry no head
	// pipeline and no approvals, and on Gitea and Forgejo, whose issue
	// search rows carry no head.
	FieldMyPRsHead Field = "my_prs_head"
	// FieldReviewRequested is whether a pull request row carries
	// [PullRequest.ReviewRequested]: yes on every product.
	FieldReviewRequested Field = "review_requested"
	// FieldChangesAtHead is whether a pull request's read tells a request for
	// changes given for its head commit from one given before it,
	// [ActionState.ChangesAtHead]: no on GitLab, whose reviewers' states name
	// no commit, so it answers only that nobody requests changes; yes on every
	// other product.
	FieldChangesAtHead Field = "changes_at_head"
	// FieldMergeBlocked is whether a pull request row carries why a merge is
	// refused, [ActionState.MergeBlocked]: yes on every product, Gitea and
	// Forgejo reading it from the target branch's protection.
	FieldMergeBlocked Field = "merge_blocked"
	// FieldArmPinsHead is whether an armed auto-merge is dropped by a later
	// push, so it merges only the head it was armed on: yes on GitLab, which
	// cancels it on new commits; unknown on GitHub, which documents that
	// only for a push by an account without write access; no on Gitea and
	// Forgejo, whose scheduled merge stores no head. Where it is not yes an
	// arm needs [MergeRequest.ArmLatestHead].
	FieldArmPinsHead Field = "arm_pins_head"
	// FieldMergeStrategy is whether [MergeRequest.Strategy] can choose among
	// the strategies a repository allows: no on GitLab, whose project and
	// merge request say how it is merged, so its
	// [RepoAffordances.MergeStrategies] tell and offer nothing to choose; yes
	// on every other product.
	FieldMergeStrategy Field = "merge_strategy"
)

// GrantCap names one thing a credential may be able to do on its instance.
type GrantCap string

// The grant capabilities, which [GrantCapabilities] lists.
const (
	// CapReadMergeState is the merge state a Merge control reads, which needs
	// push permission on one product, so a token without it makes the field
	// unknown rather than the feature absent.
	CapReadMergeState GrantCap = "read_merge_state"
)

// RepoCap names one thing a repository may allow.
type RepoCap string

// The repository capabilities, which [RepoCapabilities] lists.
const (
	// CapHasIssues is whether the repository has issues. One product varies
	// it by permission, so "no issues" and "cannot see" are different answers.
	CapHasIssues RepoCap = "has_issues"
	// CapCanPush is whether this credential may push here. One product reports
	// a role integer, from which absence of push and absence of visibility are
	// not the same.
	CapCanPush RepoCap = "can_push"
)

// verdict is one support answer held beside the evidence behind it, so the two
// cannot drift.
type verdict struct {
	ev Evidence
	s  Support
}

// archivedOr is v, or a confident no where the repository record says it is
// archived: every forge refuses a push to an archived repository
// (https://docs.github.com/en/repositories/archiving-a-github-repository/archiving-repositories,
// GitLab's config/authz/permission_groups/internal/project/archived.yml:132
// at v19.6.3-ee, Gitea's and Forgejo's routers/private/serv.go:311).
func archivedOr(archived bool, v *verdict) verdict {
	if archived {
		return verdict{s: SupportNo, ev: Evidence{Source: EvidenceResponseBody, Detail: "the repository record is archived, which no role pushes to"}}
	}
	return *v
}

// answerAt hands out m's verdict on k with fresh slices: a verdict is shared by
// every caller of the connection, so an answer a caller edits must change
// nothing the next caller reads.
func answerAt[K comparable](m map[K]verdict, k K) (Support, Evidence) {
	v := m[k]
	return v.s, evidenceCopy(&v.ev)
}

func evidenceCopy(ev *Evidence) Evidence {
	out := *ev
	out.Needs = slices.Clone(ev.Needs)
	return out
}

// EvidenceSource is the step of the resolution order that answered a
// capability: one of the seven Evidence* constants, a closed set no family
// adds to, each spelled as it crosses the wire. Its zero value is
// [EvidenceUnknown], so an [Evidence] nobody populated reads as unknown
// rather than as one of the steps.
type EvidenceSource string

// EvidenceUnknown is the zero EvidenceSource: no step of the resolution order
// answered, because the Evidence was never populated. It is the one member
// whose value is not its wire spelling, since the zero of a string is empty
// and an empty source on the wire would be indistinguishable from an omitted
// key, so the envelope renders it as "unknown".
const EvidenceUnknown EvidenceSource = ""

// String returns the member's wire spelling: each of the seven steps as it is
// spelled, and "unknown" for [EvidenceUnknown], whose value is empty. It exists for
// that one member: without it an [Evidence] nobody populated would format through %s
// or %v as the empty string, which on the wire is indistinguishable from an omitted key.
func (s EvidenceSource) String() string {
	if s == EvidenceUnknown {
		return nameUnknown
	}
	return string(s)
}

var _ fmt.Stringer = EvidenceSource("")

// Evidence records WHY a capability reads the way it does, so an unknown can be
// rendered with a reason instead of as a silent absence.
type Evidence struct {
	// Source is the step of the resolution order that answered: one of the
	// seven Evidence* constants, one per step, or [EvidenceUnknown] where none
	// did.
	Source EvidenceSource
	// Detail is the version, the endpoint, or why the answer is unknown. Text it
	// quotes from an answer has the exchange's secrets redacted.
	Detail string
	// Floor is, on a SupportNo below a version floor, the lowest version
	// that serves the answer, with Source [EvidenceVersion]; "" otherwise.
	Floor string
	// Needs is, on a SupportUnknown held from a refused version read, what
	// that read needs: each entry one credential form's need, any of which
	// reads the version. It is never empty on a refused read and nil on
	// every other answer, so a consumer tells a refusal from a wait here.
	Needs []string
}

// NeedSignIn is the [Evidence.Needs] entry where the only requirement is a
// credential the instance accepts.
const NeedSignIn = spec.NeedSignIn

// The seven evidence sources, in resolution order: cheapest first.
//
// EvidenceSwagger sits ahead of EvidenceDefault and not after it. Default is
// terminal by definition, being the answer when nothing else answered, so an
// order that reached it would stop there and no capability would ever justify
// fetching a swagger document approaching a megabyte.
const (
	// EvidenceResponseHeader is a header on a response the client already
	// made.
	EvidenceResponseHeader EvidenceSource = "response-header"
	// EvidenceResponseBody is a field in the resource's own authenticated
	// response body, which is where a RepoAffordances value comes from.
	EvidenceResponseBody EvidenceSource = "response-body"
	// EvidenceMetadata is an authenticated metadata endpoint.
	EvidenceMetadata EvidenceSource = "metadata"
	// EvidenceProbe is a bounded probe of the specific endpoint.
	EvidenceProbe EvidenceSource = "probe"
	// EvidenceVersion is inference from the instance's version. It is the
	// cheapest source in practice for one family, whose products send no
	// version header at all and separate themselves in the version body.
	EvidenceVersion EvidenceSource = "version"
	// EvidenceSwagger is the instance's swagger document. No capability
	// answers from it today: the Gitea family reads the document only in
	// detection without a pin, for the product its title names, and answers
	// the lock and the re-run from [EvidenceVersion].
	EvidenceSwagger EvidenceSource = "swagger"
	// EvidenceDefault is the answer when nothing else answered.
	EvidenceDefault EvidenceSource = "default"
)

// Product is the forge product an instance runs.
type Product int

// The Product members.
const (
	// ProductUnknown is the zero value, which no successful detection answers.
	ProductUnknown Product = iota
	// ProductGitHubCom is github.com, the instance whose API base is
	// https://api.github.com.
	ProductGitHubCom
	// ProductGHES is GitHub Enterprise Server, every other instance of the
	// GitHub family. It answers routes github.com does not, and lacks some it
	// serves.
	ProductGHES
	// ProductGitLab is gitlab.com or a self-managed GitLab.
	ProductGitLab
	// ProductGitea is Gitea.
	ProductGitea
	// ProductForgejo is Forgejo.
	ProductForgejo
)

// String returns the member's spelling: "unknown", "github.com", "ghes",
// "gitlab", "gitea" or "forgejo".
func (p Product) String() string {
	return nameOf([]string{nameUnknown, nameGitHubDotCom, "ghes", "gitlab", "gitea", "forgejo"}, p)
}

var _ fmt.Stringer = Product(0)

// ConnectionCaps is what this instance can do, whoever is asking.
//
// It is a separate scope from GrantCaps and RepoAffordances because the three
// answer differently: a capability can be disabled per repository on three of
// the four products, unauthorized per credential, or unknown for want of a safe
// probe.
type ConnectionCaps struct {
	// Family is the family the client serves. It is [FamilyUnknown] only on
	// a zero value.
	Family Family
	// Product is the product this instance runs: on the GitHub family
	// [ProductGitHubCom] where the API base is github.com's, else
	// [ProductGHES]; on the Gitea family the product its witness named. It is
	// [ProductUnknown] only on a zero value.
	Product Product
	// Version is the instance's version as its version read answered it,
	// "" where none was read. github.com holds none.
	Version string
	// VersionState is how the last version read ended.
	VersionState VersionState
	// Instance is the known instance the connection names, [InstanceOther]
	// on every other connection.
	Instance Instance
	// Pacing is the secondary limits the product publishes, zero where it
	// publishes none; Support(CapPacing) is their standing. The figures are
	// the forge's own and change with a release of this library.
	Pacing     Pacing
	fields     map[Field]verdict
	caps       map[ConnectionCap]verdict
	rerunScope RerunScope
	rerunEv    Evidence
}

// Support answers whether this instance serves k, and the evidence behind
// the answer. A key the connection holds no verdict for is SupportUnknown
// with zero evidence.
func (c ConnectionCaps) Support(k ConnectionCap) (Support, Evidence) {
	return answerAt(c.caps, k)
}

// Field answers whether this product, at this version, fills f, and the
// evidence behind the answer. A field the connection holds no verdict for is
// SupportUnknown with zero evidence.
func (c ConnectionCaps) Field(f Field) (Support, Evidence) {
	return answerAt(c.fields, f)
}

// RerunScope answers what RerunFailedChecks and RerunFailedRun start again on
// this connection, read from the route the connection re-runs through rather
// than from Product, so a release adding a route changes it, and its own
// evidence, which need not be [CapRerunChecks]'s. It is [RerunScopeUnknown]
// wherever the connection sends no re-run.
func (c ConnectionCaps) RerunScope() (RerunScope, Evidence) {
	return c.rerunScope, evidenceCopy(&c.rerunEv)
}

// VersionState is how the client's last version read ended.
type VersionState int

// The VersionState members.
const (
	// VersionUnread is the zero value: no read ended in one of the other
	// states, or the client holds no version read at all.
	VersionUnread VersionState = iota
	// VersionRead means a read answered a version, held 24 hours.
	VersionRead
	// VersionRefused means the instance refused the credential the read,
	// held 10 minutes.
	VersionRefused
	// VersionFailed means a read was sent and no usable answer came, held
	// 10 minutes.
	VersionFailed
)

// String returns the member's wire spelling: "unread", "read", "refused" or
// "failed".
func (v VersionState) String() string {
	return nameOf([]string{"unread", "read", "refused", memberFailed}, v)
}

var _ fmt.Stringer = VersionState(0)

// Pacing is a product's published secondary limits: content-generating
// requests per window, server CPU time per CPUWindow (CPUGraphQL of it for
// GraphQL), secondary points a minute on REST and GraphQL, and concurrent
// requests across both.
type Pacing struct {
	Writes      []Window
	CPU         time.Duration
	CPUGraphQL  time.Duration
	CPUWindow   time.Duration
	PointsREST  int
	PointsGraph int
	Concurrent  int
}

// Window is Limit requests allowed per Per.
type Window struct {
	Limit int
	Per   time.Duration
}

// withPacing sets caps' published pacing for product p on the instance at
// host, and its standing under [CapPacing].
func withPacing(caps *ConnectionCaps, p spec.Product, host string) {
	row := spec.PacingOf(p, host)
	writes := make([]Window, 0, len(row.Writes))
	for _, w := range row.Writes {
		writes = append(writes, Window{Limit: w.Limit, Per: w.Per})
	}
	if len(writes) == 0 {
		writes = nil
	}
	caps.Pacing = Pacing{
		Writes: writes, CPU: row.CPU, CPUGraphQL: row.CPUGraphQL, CPUWindow: row.CPUWindow,
		PointsREST: row.PointsREST, PointsGraph: row.PointsGraph, Concurrent: row.Concurrent,
	}
	s, ev := pacingSupport(row.Standing)
	caps.hold(CapPacing, s, ev)
}

// capRefused is the capability refusal of op where caps' verdict on k is
// short of yes, with nothing sent, and nil where it is yes.
func capRefused(ctx context.Context, conn *transport.Conn, op string, caps *ConnectionCaps, k ConnectionCap) error {
	s, ev := caps.Support(k)
	if s == SupportYes {
		return nil
	}
	support := transport.SupportUnknown
	if s == SupportNo {
		support = transport.SupportNo
	}
	return conn.Refuse(ctx, op, string(k), support, transport.Evidence{
		Source: string(ev.Source), Detail: transport.Own(ev.Detail), Floor: ev.Floor,
	})
}

// hold sets caps' verdict on k.
func (c *ConnectionCaps) hold(k ConnectionCap, s Support, ev Evidence) {
	if c.caps == nil {
		c.caps = map[ConnectionCap]verdict{}
	}
	c.caps[k] = verdict{s: s, ev: ev}
}

// giteaRunDated is the first Gitea release whose run record carries
// created_at and updated_at (modules/structs/repo_actions.go at v28.4.0).
const giteaRunDated = "28"

// myPRsHead is FieldMyPRsHead's verdict on product p.
func myPRsHead(p Product) verdict {
	switch p {
	case ProductGitHubCom, ProductGHES:
		return verdict{s: SupportYes, ev: Evidence{Source: EvidenceDefault, Detail: "the search rows select each pull request's head commit, its checks and its merge state"}}
	case ProductGitLab:
		return verdict{s: SupportNo, ev: Evidence{Source: EvidenceDefault, Detail: "the merge request list rows carry the head commit and no head pipeline or approvals (lib/api/entities/merge_request_basic.rb)"}}
	default:
		return verdict{s: SupportNo, ev: Evidence{Source: EvidenceDefault, Detail: "the issue search rows carry no head commit (modules/structs/issue.go PullRequestMeta)"}}
	}
}

// armPinsHead is FieldArmPinsHead's verdict on product p.
func armPinsHead(p Product) verdict {
	switch p {
	case ProductGitHubCom, ProductGHES:
		return verdict{s: SupportUnknown, ev: Evidence{Source: EvidenceDefault, Detail: "GitHub disables an auto-merge when an account without write permissions pushes, and documents nothing for a push by one with it (https://docs.github.com/en/pull-requests/collaborating-with-pull-requests/incorporating-changes-from-a-pull-request/automatically-merging-a-pull-request)"}}
	case ProductGitLab:
		return verdict{s: SupportYes, ev: Evidence{Source: EvidenceDefault, Detail: "GitLab cancels auto-merge when new commits reach the source branch (https://docs.gitlab.com/user/project/merge_requests/auto_merge/)"}}
	default:
		return verdict{s: SupportNo, ev: Evidence{Source: EvidenceDefault, Detail: "the scheduled merge stores no head and merges the pull request's head when it fires (models/pull/automerge.go:53-66 at v1.27.3)"}}
	}
}

// changesAtHeadOn is FieldChangesAtHead's verdict on product p.
func changesAtHeadOn(p Product) verdict {
	if p == ProductGitLab {
		return verdict{s: SupportNo, ev: Evidence{Source: EvidenceDefault, Detail: "GitLab keeps a reviewer's state on the merge request and names no commit for it (app/graphql/types/user_merge_request_interaction_type.rb)"}}
	}
	return verdict{s: SupportYes, ev: Evidence{Source: EvidenceDefault, Detail: "this product's review record names the commit it was given for"}}
}

// mergeBlockedDetail is FieldMergeBlocked's evidence, by whether the product
// reads it from the branch protection.
var mergeBlockedDetail = map[bool]string{
	false: "this product's pull request record states why a merge is refused",
	true:  "read from the target branch's protection, its required checks against the head's statuses and its required approvals against the official reviews",
}

// withFields holds caps' field verdicts, read from its product and the
// version it holds.
func withFields(caps *ConnectionCaps) {
	if caps.Product == ProductUnknown {
		return
	}
	caps.fields = map[Field]verdict{
		FieldRunCreatedAt:    {s: SupportYes, ev: Evidence{Source: EvidenceDefault, Detail: "every run record of this product carries its creation time"}},
		FieldRunWaitingOn:    {s: SupportYes, ev: Evidence{Source: EvidenceDefault, Detail: "this product's run record tells a run held for a person"}},
		FieldMyPRsHead:       myPRsHead(caps.Product),
		FieldReviewRequested: {s: SupportYes, ev: Evidence{Source: EvidenceDefault, Detail: "this product's pull request record names its requested reviewers"}},
		FieldChangesAtHead:   changesAtHeadOn(caps.Product),
		FieldMergeBlocked:    {s: SupportYes, ev: Evidence{Source: EvidenceDefault, Detail: mergeBlockedDetail[caps.Product == ProductGitea || caps.Product == ProductForgejo]}},
		FieldArmPinsHead:     armPinsHead(caps.Product),
		FieldMergeStrategy:   {s: SupportYes, ev: Evidence{Source: EvidenceDefault, Detail: "a merge names one of the strategies the repository allows"}},
	}
	if caps.Product == ProductGitLab {
		caps.fields[FieldMergeStrategy] = verdict{s: SupportNo, ev: Evidence{
			Source: EvidenceDefault,
			Detail: "the project's merge method decides, and a merge says only whether to squash, which MergeRequest.Intent asks for (https://docs.gitlab.com/api/merge_requests/#merge-a-merge-request)",
		}}
	}
	if caps.Product != ProductGitea {
		return
	}
	caps.fields[FieldRunWaitingOn] = verdict{s: SupportNo, ev: Evidence{
		Source: EvidenceDefault,
		Detail: "Gitea's run record carries no approval flag, and its status spells a run held for approval as it spells one held by a concurrency group",
	}}
	switch {
	case caps.VersionState == VersionRead && spec.VersionAtLeast(caps.Version, giteaRunDated):
		caps.fields[FieldRunCreatedAt] = verdict{s: SupportYes, ev: Evidence{Source: EvidenceVersion, Detail: "sent from " + giteaRunDated}}
	case caps.VersionState == VersionRead:
		caps.fields[FieldRunCreatedAt] = verdict{s: SupportNo, ev: Evidence{Source: EvidenceVersion, Detail: "sent from " + giteaRunDated, Floor: giteaRunDated}}
	default:
		caps.fields[FieldRunCreatedAt] = verdict{s: SupportUnknown, ev: Evidence{Source: EvidenceMetadata, Detail: "the instance's version is not read yet"}}
	}
}

// pacingSupport is the CapPacing answer a standing reads as.
func pacingSupport(s spec.Standing) (Support, Evidence) {
	switch s {
	case spec.Published:
		return SupportYes, Evidence{Source: EvidenceDefault, Detail: string(spec.Published)}
	case spec.AdministratorSet:
		return SupportUnknown, Evidence{Source: EvidenceDefault, Detail: string(spec.AdministratorSet)}
	case spec.Unpublished:
	}
	return SupportNo, Evidence{Source: EvidenceDefault, Detail: string(spec.Unpublished)}
}

// RerunScope is what a re-run starts again, which is what a consumer words its
// re-run control from.
type RerunScope int

// The RerunScope members.
const (
	// RerunScopeUnknown is the zero value: the connection holds no re-run
	// route, or refuses its re-run before any request.
	RerunScopeUnknown RerunScope = iota
	// RerunScopeFailedJobs means a re-run starts the run's failed jobs again
	// and leaves its passed jobs alone; the jobs a product adds to them are
	// stated on the re-run operations.
	RerunScopeFailedJobs
	// RerunScopeWholeRun means a re-run starts the whole finished run again,
	// its passed jobs included.
	RerunScopeWholeRun
)

// String returns the member's wire spelling: "unknown", "failed_jobs" or
// "whole_run".
func (r RerunScope) String() string {
	return nameOf([]string{nameUnknown, "failed_jobs", "whole_run"}, r)
}

var _ fmt.Stringer = RerunScope(0)

// GrantCaps is what this credential can do on this instance. A capability the
// token cannot see is a grant fact, not a software fact.
type GrantCaps struct {
	caps    map[GrantCap]verdict
	holds   map[string]verdict
	reaches *verdict
}

// Support answers whether this credential holds k, and the evidence behind
// the answer. A key the grant holds no verdict for is SupportUnknown with
// zero evidence.
func (g GrantCaps) Support(k GrantCap) (Support, Evidence) {
	return answerAt(g.caps, k)
}

// Reaches answers whether the credential reaches the owner WithProbe named,
// and why: SupportUnknown where no probe ran.
func (g GrantCaps) Reaches() (Support, Evidence) {
	if g.reaches == nil {
		return SupportUnknown, notProbed
	}
	return g.reaches.s, evidenceCopy(&g.reaches.ev)
}

// Holds answers whether the credential holds the permission WithProbe named,
// and why: SupportUnknown for a permission not probed.
func (g GrantCaps) Holds(permission string) (Support, Evidence) {
	if _, ok := g.holds[permission]; !ok {
		return SupportUnknown, notProbed
	}
	return answerAt(g.holds, permission)
}

// notProbed is the evidence of a probe answer GrantCaps was not asked for.
var notProbed = Evidence{Source: EvidenceDefault, Detail: "not probed: GrantCaps was not called WithProbe naming it"}

// RepoAffordances is what this repository allows, read from its own
// authenticated record wherever the record answers.
type RepoAffordances struct {
	// DefaultBranch is the repository's default branch.
	DefaultBranch string
	caps          map[RepoCap]verdict
	// MergeStrategies is the merge strategies this repository allows, in the
	// family's own spellings: a style the repository record switches on, never
	// one it disables. On a family whose merge takes no strategy (GitLab), it is
	// the project's merge method and whether squash is allowed, display text no
	// MergeRequest.Strategy takes; squash is expressed there through
	// MergeRequest.Intent. MergeRequest.Strategy is checked locally against the
	// family's closed set rather than this list, so a strategy the repository
	// disables comes back as the forge's own refusal.
	MergeStrategies []string
}

// Support answers whether this repository allows k, and the evidence behind
// the answer. A key the record answered nothing for is SupportUnknown.
func (a RepoAffordances) Support(k RepoCap) (Support, Evidence) {
	return answerAt(a.caps, k)
}

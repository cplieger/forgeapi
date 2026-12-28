package rowcontract

import (
	"cmp"
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	ghmerge "github.com/cplieger/forgeapi/v3/github/merge"
	ghsec "github.com/cplieger/forgeapi/v3/github/security"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
	glmerge "github.com/cplieger/forgeapi/v3/gitlab/merge"
	glsec "github.com/cplieger/forgeapi/v3/gitlab/security"
)

// The findings row and the merge row, each field's meaning and scale stated
// once for both packages of a pair. Expected row values are each forge's own
// spellings: GitHub's REST and GraphQL references
// (https://docs.github.com/en/rest/code-scanning/code-scanning, .../rest/dependabot/alerts,
// .../rest/secret-scanning/secret-scanning, .../graphql/reference/enums#mergequeueentrystate)
// and GitLab v19.6.3-ee ee/app/graphql/types/vulnerability_state_enum.rb and
// ee/app/models/merge_trains/car.rb:172-201, as the fakes reproduce them.

const (
	github = "github"
	gitlab = "gitlab"

	ghRepo   = "octo/widgets"
	ghRepoID = 4242
	ghHead   = "5a1c9e0b7d3f2468ace0bdf13579bdf02468ace1"
	glRepoID = 7
	glHead   = "0123456789abcdef0123456789abcdef01234567"
	secret   = "test-token"
)

// columns are each enumerated row field's values, the unknown one first.
var columns = map[string][]string{
	"class":    {"unknown", "code", "dependency", "secret", "other"},
	"severity": {"unknown", "critical", "high", "medium", "low", "info"},
	"state":    {"unknown", "open", "confirmed", "closed"},
	"validity": {"unknown", "active", "inactive"},
	"leaked":   {"unknown", "yes", "no"},
	"presence": {"unknown", "open", "closed", "gone"},
	"pr":       {"unknown", "open", "merged", "closed"},
	"entry":    {"unknown", "none", "waiting", "checking", "mergeable", "unmergeable", "locked", "merging"},
	"outcome":  {"unknown", "merged", "enqueued", "accepted", "armed", "not queued", "refused"},
}

// never is the row values a forge never answers, by column.
var never = map[string]map[string][]string{
	"class":   {github: {"other"}},
	"state":   {github: {"confirmed"}},
	"entry":   {github: {"merging"}, gitlab: {"locked"}},
	"outcome": {gitlab: {"accepted"}},
}

var (
	ghClasses = map[ghsec.Class]named{
		ghsec.ClassUnknown: {"ClassUnknown", "unknown"}, ghsec.ClassCode: {"ClassCode", "code"},
		ghsec.ClassDependency: {"ClassDependency", "dependency"}, ghsec.ClassSecret: {"ClassSecret", "secret"},
	}
	ghSeverities = map[ghsec.Severity]named{
		ghsec.SeverityUnknown: {"SeverityUnknown", "unknown"}, ghsec.SeverityCritical: {"SeverityCritical", "critical"},
		ghsec.SeverityHigh: {"SeverityHigh", "high"}, ghsec.SeverityMedium: {"SeverityMedium", "medium"},
		ghsec.SeverityLow: {"SeverityLow", "low"}, ghsec.SeverityInfo: {"SeverityInfo", "info"},
	}
	ghStates = map[ghsec.State]named{
		ghsec.StateUnknown: {"StateUnknown", "unknown"}, ghsec.StateOpen: {"StateOpen", "open"},
		ghsec.StateDismissed: {"StateDismissed", "closed"}, ghsec.StateFixed: {"StateFixed", "closed"},
		ghsec.StateAutoDismissed: {"StateAutoDismissed", "closed"}, ghsec.StateResolved: {"StateResolved", "closed"},
	}
	ghValidities = map[ghsec.Validity]named{
		ghsec.ValidityUnknown: {"ValidityUnknown", "unknown"}, ghsec.ValidityActive: {"ValidityActive", "active"},
		ghsec.ValidityInactive: {"ValidityInactive", "inactive"},
	}
	ghFlags = map[ghsec.Flag]named{
		ghsec.FlagUnknown: {"FlagUnknown", "unknown"}, ghsec.FlagYes: {"FlagYes", "yes"}, ghsec.FlagNo: {"FlagNo", "no"},
	}
	ghPresences = map[ghsec.Presence]named{
		ghsec.PresenceUnknown: {"PresenceUnknown", "unknown"}, ghsec.PresenceOpen: {"PresenceOpen", "open"},
		ghsec.PresenceClosed: {"PresenceClosed", "closed"}, ghsec.PresenceGone: {"PresenceGone", "gone"},
	}
	glClasses = map[glsec.Class]named{
		glsec.ClassUnknown: {"ClassUnknown", "unknown"}, glsec.ClassCode: {"ClassCode", "code"},
		glsec.ClassDependency: {"ClassDependency", "dependency"}, glsec.ClassSecret: {"ClassSecret", "secret"},
		glsec.ClassOther: {"ClassOther", "other"},
	}
	glSeverities = map[glsec.Severity]named{
		glsec.SeverityUnknown: {"SeverityUnknown", "unknown"}, glsec.SeverityCritical: {"SeverityCritical", "critical"},
		glsec.SeverityHigh: {"SeverityHigh", "high"}, glsec.SeverityMedium: {"SeverityMedium", "medium"},
		glsec.SeverityLow: {"SeverityLow", "low"}, glsec.SeverityInfo: {"SeverityInfo", "info"},
	}
	glStates = map[glsec.State]named{
		glsec.StateUnknown: {"StateUnknown", "unknown"}, glsec.StateOpen: {"StateOpen", "open"},
		glsec.StateConfirmed: {"StateConfirmed", "confirmed"}, glsec.StateResolved: {"StateResolved", "closed"},
		glsec.StateDismissed: {"StateDismissed", "closed"},
	}
	glValidities = map[glsec.Validity]named{
		glsec.ValidityUnknown: {"ValidityUnknown", "unknown"}, glsec.ValidityActive: {"ValidityActive", "active"},
		glsec.ValidityInactive: {"ValidityInactive", "inactive"},
	}
	glPresences = map[glsec.Presence]named{
		glsec.PresenceUnknown: {"PresenceUnknown", "unknown"}, glsec.PresenceOpen: {"PresenceOpen", "open"},
		glsec.PresenceClosed: {"PresenceClosed", "closed"}, glsec.PresenceGone: {"PresenceGone", "gone"},
	}
	prStates = map[forgeapi.PRState]named{
		forgeapi.PRStateUnknown: {"PRStateUnknown", "unknown"}, forgeapi.PRStateOpen: {"PRStateOpen", "open"},
		forgeapi.PRStateMerged: {"PRStateMerged", "merged"}, forgeapi.PRStateClosed: {"PRStateClosed", "closed"},
	}
	ghEntries = map[ghmerge.EntryState]named{
		ghmerge.EntryUnknown: {"EntryUnknown", "unknown"}, ghmerge.EntryNone: {"EntryNone", "none"},
		ghmerge.EntryWaiting: {"EntryWaiting", "waiting"}, ghmerge.EntryChecking: {"EntryChecking", "checking"},
		ghmerge.EntryMergeable: {"EntryMergeable", "mergeable"}, ghmerge.EntryUnmergeable: {"EntryUnmergeable", "unmergeable"},
		ghmerge.EntryLocked: {"EntryLocked", "locked"},
	}
	glEntries = map[glmerge.EntryState]named{
		glmerge.EntryUnknown: {"EntryUnknown", "unknown"}, glmerge.EntryNone: {"EntryNone", "none"},
		glmerge.EntryWaiting: {"EntryWaiting", "waiting"}, glmerge.EntryChecking: {"EntryChecking", "checking"},
		glmerge.EntryMergeable: {"EntryMergeable", "mergeable"}, glmerge.EntryUnmergeable: {"EntryUnmergeable", "unmergeable"},
		glmerge.EntryMerging: {"EntryMerging", "merging"},
	}
	ghOutcomes = map[ghmerge.OutcomeState]named{
		ghmerge.OutcomeUnknown: {"OutcomeUnknown", "unknown"}, ghmerge.OutcomeMerged: {"OutcomeMerged", "merged"},
		ghmerge.OutcomeEnqueued: {"OutcomeEnqueued", "enqueued"}, ghmerge.OutcomeAccepted: {"OutcomeAccepted", "accepted"},
		ghmerge.OutcomeArmed: {"OutcomeArmed", "armed"}, ghmerge.OutcomeNotQueued: {"OutcomeNotQueued", "not queued"},
		ghmerge.OutcomeRefused: {"OutcomeRefused", "refused"},
	}
	glOutcomes = map[glmerge.OutcomeState]named{
		glmerge.OutcomeUnknown: {"OutcomeUnknown", "unknown"}, glmerge.OutcomeMerged: {"OutcomeMerged", "merged"},
		glmerge.OutcomeEnqueued: {"OutcomeEnqueued", "enqueued"}, glmerge.OutcomeArmed: {"OutcomeArmed", "armed"},
		glmerge.OutcomeNotQueued: {"OutcomeNotQueued", "not queued"}, glmerge.OutcomeRefused: {"OutcomeRefused", "refused"},
	}
)

var enums = []enum{
	{column: "class", forge: github, dir: "github/security", typ: "Class", members: table(ghClasses)},
	{column: "severity", forge: github, dir: "github/security", typ: "Severity", members: table(ghSeverities)},
	{column: "state", forge: github, dir: "github/security", typ: "State", members: table(ghStates)},
	{column: "validity", forge: github, dir: "github/security", typ: "Validity", members: table(ghValidities)},
	{column: "leaked", forge: github, dir: "github/security", typ: "Flag", members: table(ghFlags)},
	{column: "presence", forge: github, dir: "github/security", typ: "Presence", members: table(ghPresences)},
	{column: "class", forge: gitlab, dir: "gitlab/security", typ: "Class", members: table(glClasses)},
	{column: "severity", forge: gitlab, dir: "gitlab/security", typ: "Severity", members: table(glSeverities)},
	{column: "state", forge: gitlab, dir: "gitlab/security", typ: "State", members: table(glStates)},
	{column: "validity", forge: gitlab, dir: "gitlab/security", typ: "Validity", members: table(glValidities)},
	{column: "presence", forge: gitlab, dir: "gitlab/security", typ: "Presence", members: table(glPresences)},
	{column: "pr", forge: github, dir: ".", typ: "PRState", members: table(prStates)},
	{column: "pr", forge: gitlab, dir: ".", typ: "PRState", members: table(prStates)},
	{column: "entry", forge: github, dir: "github/merge", typ: "EntryState", members: table(ghEntries)},
	{column: "entry", forge: gitlab, dir: "gitlab/merge", typ: "EntryState", members: table(glEntries)},
	{column: "outcome", forge: github, dir: "github/merge", typ: "OutcomeState", members: table(ghOutcomes)},
	{column: "outcome", forge: gitlab, dir: "gitlab/merge", typ: "OutcomeState", members: table(glOutcomes)},
}

// findingRow is the findings row.
type findingRow struct {
	detectedAt                     time.Time
	repo, id, tool, ruleID         string
	ruleSummary, path              string
	ecosystem, pkg, manifest, kind string
	link                           string
	class, severity, state         string
	validity, leaked               string
	startLine, endLine             int
	// rated is a severity that says how bad the weakness is, and not how a
	// tool rates its rule.
	rated bool
}

// mergeRow is the merge row, and outcome a write's or a status read's
// answer on it.
type mergeRow struct {
	enqueuedAt  time.Time
	head        string
	branch      string
	state       string
	entry       string
	pr          int
	position    int
	queue       bool
	outcome     string
	refusalSet  bool
	positionSet bool
}

func githubFinding(f ghsec.Finding) findingRow {
	return findingRow{
		repo: f.Repo.Selector, class: ghClasses[f.Class].row, id: f.ID, tool: f.Tool.Name,
		ruleID: f.Rule.ID, ruleSummary: f.Rule.Summary, severity: ghSeverities[f.Severity].row, rated: f.SecurityRated, state: ghStates[f.State].row,
		path: f.Location.Path, startLine: f.Location.StartLine, endLine: f.Location.EndLine,
		ecosystem: f.Package.Ecosystem, pkg: f.Package.Name, manifest: f.Package.Manifest,
		kind: f.Secret.Kind, validity: ghValidities[f.Secret.Validity].row, leaked: ghFlags[f.Secret.PubliclyLeaked].row,
		detectedAt: f.CreatedAt, link: f.WebURL,
	}
}

// gitlabFinding maps f; GitLab never names an ecosystem or a public leak,
// so those fields hold their unknown.
func gitlabFinding(f glsec.Finding) findingRow {
	return findingRow{
		repo: f.Repo.Selector, class: glClasses[f.Class].row, id: f.ID, tool: f.Scanner,
		ruleID: f.Identifier, ruleSummary: f.Title, severity: glSeverities[f.Severity].row, rated: true, state: glStates[f.State].row,
		path: f.File, startLine: f.StartLine, endLine: f.EndLine, pkg: f.Package, manifest: f.Manifest,
		kind: f.SecretKind, validity: glValidities[f.Validity].row, leaked: "unknown",
		detectedAt: f.DetectedAt, link: f.WebURL,
	}
}

func githubTarget(t ghmerge.Target) mergeRow {
	branch := t.BaseRef
	if t.Stack != nil {
		branch = t.Stack.Trunk
	}
	return mergeRow{
		pr: t.PR, state: prStates[t.State].row, head: t.HeadSHA, queue: t.Queue, entry: ghEntries[t.Entry.State].row,
		position: t.Entry.Position, positionSet: t.Entry.Position != ghmerge.PositionUnknown, branch: branch, enqueuedAt: t.Entry.EnqueuedAt,
	}
}

func gitlabTarget(t glmerge.Target) mergeRow {
	return mergeRow{
		pr: t.PR, state: prStates[t.State].row, head: t.HeadSHA, queue: t.Queue, entry: glEntries[t.Entry.State].row,
		position: t.Entry.Position, positionSet: t.Entry.Position != glmerge.PositionUnknown, branch: t.Entry.Branch, enqueuedAt: t.Entry.EnqueuedAt,
	}
}

func githubOutcome(o ghmerge.Outcome) mergeRow {
	return mergeRow{outcome: ghOutcomes[o.State].row, refusalSet: o.Refusal != nil}
}

func gitlabOutcome(o glmerge.Outcome) mergeRow {
	return mergeRow{outcome: glOutcomes[o.State].row, refusalSet: o.Refusal != nil}
}

// TestParallelExtensionShapes holds each pair to its row: every member of
// each package's enumerations has one row value, every row value a forge
// answers has a member, and every recorded answer and fake case, run through
// each package's own function, fills the row with the forge's meaning.
func TestParallelExtensionShapes(t *testing.T) {
	t.Run("members", testMembers)
	t.Run("github_findings", testGitHubFindings)
	t.Run("gitlab_findings", testGitLabFindings)
	t.Run("presence", testPresence)
	t.Run("github_targets", testGitHubTargets)
	t.Run("gitlab_targets", testGitLabTargets)
	t.Run("outcomes", testOutcomes)
}

func testMembers(t *testing.T) {
	hit := map[string]map[string]map[string]bool{}
	for _, e := range enums {
		decl := declared(t, e.dir, e.typ)
		for value, name := range decl {
			m, ok := e.members[value]
			switch {
			case !ok:
				t.Errorf("%s.%s member %s maps to no row value", e.dir, e.typ, name)
			case m.name != name:
				t.Errorf("%s.%s member %d is %s, the mapper names %s", e.dir, e.typ, value, name, m.name)
			}
		}
		for value, m := range e.members {
			if _, ok := decl[value]; !ok {
				t.Errorf("%s.%s has no member %s the mapper names", e.dir, e.typ, m.name)
			}
			if !slices.Contains(columns[e.column], m.row) {
				t.Errorf("%s.%s member %s maps to %q, not a %s value", e.dir, e.typ, m.name, m.row, e.column)
			}
			if slices.Contains(never[e.column][e.forge], m.row) {
				t.Errorf("%s.%s member %s maps to %q, which %s never answers", e.dir, e.typ, m.name, m.row, e.forge)
			}
		}
		if e.members[0].row != "unknown" {
			t.Errorf("%s.%s zero member maps to %q, want unknown", e.dir, e.typ, e.members[0].row)
		}
		if hit[e.column] == nil {
			hit[e.column] = map[string]map[string]bool{}
		}
		if hit[e.column][e.forge] == nil {
			hit[e.column][e.forge] = map[string]bool{}
		}
		for _, m := range e.members {
			hit[e.column][e.forge][m.row] = true
		}
	}
	for column, forges := range hit {
		for forge, values := range forges {
			for _, v := range columns[column] {
				if !values[v] && !slices.Contains(never[column][forge], v) {
					t.Errorf("row value %s %q has no member on %s", column, v, forge)
				}
			}
		}
	}
}

// ghFixtures are GitHub's own examples from its REST description, in
// github/security's testdata.
var ghFixtures = []struct {
	file  string
	alert githubtest.AlertClass
	class ghsec.Class
}{
	{"code-scanning-alert-items.json", githubtest.AlertCode, ghsec.ClassCode},
	{"code-scanning-alert.json", githubtest.AlertCode, ghsec.ClassCode},
	{"dependabot-alerts-for-repository.json", githubtest.AlertDependabot, ghsec.ClassDependency},
	{"dependabot-alert-open.json", githubtest.AlertDependabot, ghsec.ClassDependency},
	{"secret-scanning-alert-list.json", githubtest.AlertSecret, ghsec.ClassSecret},
	{"secret-scanning-alert-open.json", githubtest.AlertSecret, ghsec.ClassSecret},
}

// GitHub's spellings, by FA's mapping: severity one to one, a code-scanning
// rule without a security level by its rule severity, and every closed state
// closed.
var (
	ghNativeStates   = map[string]string{"open": "open", "dismissed": "closed", "fixed": "closed", "auto_dismissed": "closed", "resolved": "closed"}
	ghFilterStates   = map[string]ghsec.State{"open": ghsec.StateOpen, "dismissed": ghsec.StateDismissed, "fixed": ghsec.StateFixed, "auto_dismissed": ghsec.StateAutoDismissed, "resolved": ghsec.StateResolved}
	ghNativeSeverity = map[string]string{"critical": "critical", "high": "high", "medium": "medium", "low": "low"}
	ghRuleSeverity   = map[string]string{"error": "high", "warning": "medium", "note": "low", "none": "info"}
	ghClassStates    = map[ghsec.Class][]string{
		ghsec.ClassCode:       {"open", "dismissed", "fixed"},
		ghsec.ClassDependency: {"open", "dismissed", "fixed", "auto_dismissed"},
		ghsec.ClassSecret:     {"open", "resolved"},
	}
)

// variant is a change to a recorded alert, naming what it sets.
type variant struct {
	set  func(map[string]any)
	name string
}

func ghVariants(t *testing.T, class ghsec.Class) []variant {
	t.Helper()
	var out []variant
	for _, s := range ghClassStates[class] {
		out = append(out, variant{name: "state_" + s, set: func(r map[string]any) { r["state"] = s }})
	}
	switch class {
	case ghsec.ClassCode:
		for s := range ghNativeSeverity {
			out = append(out, variant{name: "level_" + s, set: func(r map[string]any) { put(r, "rule.security_severity_level", s) }})
		}
		for s := range ghRuleSeverity {
			out = append(out, variant{name: "rule_" + s, set: func(r map[string]any) {
				put(r, "rule.security_severity_level", nil)
				put(r, "rule.severity", s)
			}})
		}
	case ghsec.ClassDependency:
		for s := range ghNativeSeverity {
			out = append(out, variant{name: "advisory_" + s, set: func(r map[string]any) { put(r, "security_advisory.severity", s) }})
		}
	case ghsec.ClassSecret:
		for _, v := range []any{"active", "inactive", "unknown", nil} {
			out = append(out, variant{name: "validity_" + label(v), set: func(r map[string]any) { r["validity"] = v }})
		}
		for _, v := range []any{true, false, nil} {
			out = append(out, variant{name: "leaked_" + label(v), set: func(r map[string]any) { r["publicly_leaked"] = v }})
		}
		out = append(out, variant{name: "leaked_absent", set: func(r map[string]any) { delete(r, "publicly_leaked") }})
	default:
		t.Fatalf("Setup: no variants for class %v", class)
	}
	return out
}

func testGitHubFindings(t *testing.T) {
	for _, fx := range ghFixtures {
		recs := ghRecords(t, fx.file)
		cases := map[string]map[string]any{}
		for i, r := range recs {
			cases[fx.file+"_"+strconv.Itoa(i)] = r
		}
		for _, v := range ghVariants(t, fx.class) {
			r := clone(t, recs[0])
			v.set(r)
			cases[fx.file+"_"+v.name] = r
		}
		for name, rec := range cases {
			t.Run(strings.ReplaceAll(name, ".json", ""), func(t *testing.T) {
				f := ghEstate(t)
				f.Security.Add(ghRepo, fx.alert, rec)
				filter := &ghsec.Filter{States: []ghsec.State{ghFilterStates[str(rec["state"])]}}
				page, err := ghsec.ListFindings(t.Context(), f.Client(t, secret), ghRef(), fx.class, filter)
				if err != nil || len(page.Items) != 1 {
					t.Fatalf("ListFindings = (%d rows, %v), want the one alert", len(page.Items), err)
				}
				holdFinding(t, githubFinding(page.Items[0]), ghExpected(t, fx.class, rec))
			})
		}
	}
}

// ghExpected is the row rec promises on class, from FA's findings table.
func ghExpected(t *testing.T, class ghsec.Class, rec map[string]any) findingRow {
	t.Helper()
	w := findingRow{
		repo: ghRepo, class: ghClasses[class].row, id: str(rec["number"]), state: ghNativeStates[str(rec["state"])],
		detectedAt: at(t, str(rec["created_at"])), link: str(rec["html_url"]), validity: "unknown", leaked: "unknown", severity: "unknown",
	}
	switch class {
	case ghsec.ClassCode:
		w.tool, w.ruleID, w.ruleSummary = str(dig(rec, "tool.name")), str(dig(rec, "rule.id")), str(dig(rec, "rule.description"))
		if s := str(dig(rec, "rule.security_severity_level")); s != "" {
			w.severity, w.rated = ghNativeSeverity[s], true
		} else {
			w.severity = ghRuleSeverity[str(dig(rec, "rule.severity"))]
		}
		w.path = str(dig(rec, "most_recent_instance.location.path"))
		w.startLine, w.endLine = num(dig(rec, "most_recent_instance.location.start_line")), num(dig(rec, "most_recent_instance.location.end_line"))
	case ghsec.ClassDependency:
		w.tool, w.ruleID, w.ruleSummary = "Dependabot", str(dig(rec, "security_advisory.ghsa_id")), str(dig(rec, "security_advisory.summary"))
		w.severity, w.rated = ghNativeSeverity[str(dig(rec, "security_advisory.severity"))], true
		w.ecosystem, w.pkg, w.manifest = str(dig(rec, "dependency.package.ecosystem")), str(dig(rec, "dependency.package.name")), str(dig(rec, "dependency.manifest_path"))
	case ghsec.ClassSecret:
		w.tool, w.ruleID, w.ruleSummary = "Secret scanning", str(rec["secret_type"]), str(rec["secret_type_display_name"])
		w.kind = w.ruleSummary
		w.validity = map[string]string{"active": "active", "inactive": "inactive"}[str(rec["validity"])]
		if w.validity == "" {
			w.validity = "unknown"
		}
		switch rec["publicly_leaked"] {
		case true:
			w.leaked = "yes"
		case false:
			w.leaked = "no"
		}
		w.path = str(dig(rec, "first_location_detected.path"))
		w.startLine, w.endLine = num(dig(rec, "first_location_detected.start_line")), num(dig(rec, "first_location_detected.end_line"))
	default:
		t.Fatalf("Setup: no row shape for class %v", class)
	}
	return w
}

// glReportClass is the class each GitLab report type is read under, the
// report types of ee/app/models/concerns/ee/enums/vulnerability.rb:8-18.
var glReportClass = map[string]glsec.Class{
	"SAST": glsec.ClassCode, "SARIF": glsec.ClassCode,
	"DEPENDENCY_SCANNING": glsec.ClassDependency, "CONTAINER_SCANNING": glsec.ClassDependency,
	"SECRET_DETECTION": glsec.ClassSecret,
	"DAST":             glsec.ClassOther, "API_FUZZING": glsec.ClassOther, "COVERAGE_FUZZING": glsec.ClassOther,
	"CLUSTER_IMAGE_SCANNING": glsec.ClassOther, "CONTAINER_SCANNING_FOR_REGISTRY": glsec.ClassOther, "GENERIC": glsec.ClassOther,
}

// GitLab's spellings (ee/app/graphql/types/vulnerability_state_enum.rb,
// vulnerability_severity_enum.rb, finding_token_status_state_enum.rb).
var (
	glNativeStates   = map[string]string{"DETECTED": "open", "CONFIRMED": "confirmed", "RESOLVED": "closed", "DISMISSED": "closed"}
	glNativeSeverity = map[string]string{"CRITICAL": "critical", "HIGH": "high", "MEDIUM": "medium", "LOW": "low", "INFO": "info", "UNKNOWN": "unknown"}
	glNativeValidity = map[string]string{"ACTIVE": "active", "INACTIVE": "inactive", "": "unknown"}
)

// glFinding is a finding of report type rt as GitLab answers one, its
// location the one vulnerability_location_type.rb:19-39 names for rt.
func glFinding(rt string) gitlabtest.Vulnerability {
	v := gitlabtest.Vulnerability{
		ID: 101, Project: "group/app", Title: "Finding of " + rt, Severity: "HIGH", State: "DETECTED", ReportType: rt,
		Scanner: "Scanner " + rt, PrimaryID: "CWE-79", PrimaryName: "CWE-79", DetectedAt: time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC),
	}
	switch rt {
	case "DEPENDENCY_SCANNING":
		v.File, v.Package, v.PackageVersion = "go.sum", "golang.org/x/net", "0.1.0"
	case "CONTAINER_SCANNING", "CONTAINER_SCANNING_FOR_REGISTRY", "CLUSTER_IMAGE_SCANNING":
		v.Image, v.Package, v.PackageVersion = "registry.example/app:1", "openssl", "3.0.1"
	case "DAST", "API_FUZZING":
		v.Host, v.RequestPath = "https://app.example", "/login"
	case "GENERIC":
	default:
		v.File, v.StartLine, v.EndLine = "app/handler.go", 12, 14
	}
	if rt == "SECRET_DETECTION" {
		v.PrimaryName, v.TokenStatus = "AWS access token", "ACTIVE"
	}
	return v
}

func testGitLabFindings(t *testing.T) {
	cases := map[string]gitlabtest.Vulnerability{}
	for rt := range glReportClass {
		cases["type_"+rt] = glFinding(rt)
	}
	for s := range glNativeSeverity {
		v := glFinding("SAST")
		v.Severity = s
		cases["severity_"+s] = v
	}
	for s := range glNativeStates {
		v := glFinding("SAST")
		v.State = s
		cases["state_"+s] = v
	}
	for s := range glNativeValidity {
		v := glFinding("SECRET_DETECTION")
		v.TokenStatus = s
		cases["validity_"+cmp.Or(s, "none")] = v
	}
	for name, v := range cases {
		t.Run(name, func(t *testing.T) {
			holdGitLabFinding(t, glsec.ProjectScope(forgeapi.RepoRef{Family: forgeapi.FamilyGitLab, Selector: v.Project}), v)
		})
	}
	t.Run("group_read", func(t *testing.T) {
		v := glFinding("SAST")
		v.Project = "group/lib"
		holdGitLabFinding(t, glsec.GroupScope("group"), v)
	})
}

func holdGitLabFinding(t *testing.T, s glsec.Scope, v gitlabtest.Vulnerability) {
	t.Helper()
	f := glEstate(t)
	f.Security.Add(&v)
	class := glReportClass[v.ReportType]
	all := &glsec.Filter{States: []glsec.State{glsec.StateOpen, glsec.StateConfirmed, glsec.StateResolved, glsec.StateDismissed}}
	got, err := glsec.ListFindings(t.Context(), f.Client(t, secret), s, class, all)
	if err != nil || len(got.Items) != 1 {
		t.Fatalf("ListFindings = (%d rows, %v), want the one finding", len(got.Items), err)
	}
	row := gitlabFinding(got.Items[0])
	w := findingRow{
		repo: v.Project, class: glClasses[class].row, id: "gid://gitlab/Vulnerability/" + strconv.FormatInt(v.ID, 10),
		tool: v.Scanner, ruleID: v.PrimaryID, ruleSummary: v.Title, severity: glNativeSeverity[v.Severity], rated: true, state: glNativeStates[v.State],
		pkg: v.Package, validity: "unknown", leaked: "unknown", detectedAt: v.DetectedAt, link: row.link,
	}
	switch {
	case v.Image != "":
		w.manifest = v.Image
	case v.Package != "":
		w.manifest = v.File
	default:
		w.path, w.startLine, w.endLine = v.File, v.StartLine, v.EndLine
	}
	if class == glsec.ClassSecret {
		w.kind, w.validity = v.PrimaryName, glNativeValidity[v.TokenStatus]
	}
	if !strings.HasSuffix(row.link, "/"+v.Project+"/-/security/vulnerabilities/"+strconv.FormatInt(v.ID, 10)) {
		t.Errorf("link = %q, want the finding's page", row.link)
	}
	holdFinding(t, row, w)
}

func holdFinding(t *testing.T, got, want findingRow) {
	t.Helper()
	for _, c := range []struct{ field, got, want string }{
		{"repo", got.repo, want.repo},
		{"class", got.class, want.class},
		{"id", got.id, want.id},
		{"tool", got.tool, want.tool},
		{"rule id", got.ruleID, want.ruleID},
		{"rule summary", got.ruleSummary, want.ruleSummary},
		{"severity", got.severity, want.severity},
		{"state", got.state, want.state},
		{"path", got.path, want.path},
		{"ecosystem", got.ecosystem, want.ecosystem},
		{"package", got.pkg, want.pkg},
		{"manifest", got.manifest, want.manifest},
		{"secret kind", got.kind, want.kind},
		{"validity", got.validity, want.validity},
		{"publicly leaked", got.leaked, want.leaked},
		{"link", got.link, want.link},
	} {
		if c.got != c.want {
			t.Errorf("%s = %q, want %q", c.field, c.got, c.want)
		}
	}
	if got.startLine != want.startLine || got.endLine != want.endLine {
		t.Errorf("lines = %d to %d, want %d to %d", got.startLine, got.endLine, want.startLine, want.endLine)
	}
	if !got.detectedAt.Equal(want.detectedAt) || got.detectedAt.IsZero() {
		t.Errorf("detected at = %v, want %v", got.detectedAt, want.detectedAt)
	}
}

func testPresence(t *testing.T) {
	for _, fx := range ghFixtures {
		states := append(slices.Clone(ghClassStates[fx.class]), "withdrawn")
		for _, s := range states {
			t.Run("github_"+string(fx.alert)+"_"+s, func(t *testing.T) {
				f := ghEstate(t)
				rec := clone(t, ghRecords(t, fx.file)[0])
				rec["number"], rec["state"] = 7, s
				f.Security.Add(ghRepo, fx.alert, rec)
				want := map[string]string{"open": "open", "withdrawn": "unknown"}[s]
				if want == "" {
					want = "closed"
				}
				p, err := ghsec.ConfirmFinding(t.Context(), f.Client(t, secret), ghRef(), fx.class, "7")
				if err != nil || ghPresences[p].row != want {
					t.Errorf("ConfirmFinding = (%v, %v), want %s", ghPresences[p].row, err, want)
				}
			})
		}
	}
	t.Run("github_code_gone", func(t *testing.T) {
		p, err := ghsec.ConfirmFinding(t.Context(), ghEstate(t).Client(t, secret), ghRef(), ghsec.ClassCode, "99")
		if err != nil || ghPresences[p].row != "gone" {
			t.Errorf("ConfirmFinding = (%v, %v), want gone", ghPresences[p].row, err)
		}
	})
	for _, s := range []string{"DETECTED", "CONFIRMED", "RESOLVED", "DISMISSED", "ARCHIVED", ""} {
		t.Run("gitlab_"+cmp.Or(s, "gone"), func(t *testing.T) {
			f := glEstate(t)
			v := glFinding("SAST")
			f.Security.Add(&v)
			want := map[string]string{"DETECTED": "open", "CONFIRMED": "open", "RESOLVED": "closed", "DISMISSED": "closed", "ARCHIVED": "unknown", "": "gone"}[s]
			if s == "" {
				f.Security.Delete(v.ID)
			} else {
				f.Security.Set(v.ID, s)
			}
			p, err := glsec.ConfirmFinding(t.Context(), f.Client(t, secret), "gid://gitlab/Vulnerability/101")
			if err != nil || glPresences[p].row != want {
				t.Errorf("ConfirmFinding = (%v, %v), want %s", glPresences[p].row, err, want)
			}
		})
	}
}

// ghEntryStates are GitHub's MergeQueueEntryState members and their row
// values.
var ghEntryStates = map[string]string{
	"QUEUED": "waiting", "AWAITING_CHECKS": "checking", "MERGEABLE": "mergeable", "UNMERGEABLE": "unmergeable", "LOCKED": "locked",
}

func testGitHubTargets(t *testing.T) {
	f := ghEstate(t)
	type native struct {
		pr    *githubtest.PullRequest
		entry string
		state string
	}
	var natives []native
	add := func(n native) {
		f.Pulls.Add(ghRepo, n.pr)
		natives = append(natives, n)
	}
	number := 0
	for _, raw := range slices.Sorted(maps.Keys(ghEntryStates)) {
		number++
		pr := ghPull(number)
		pr.MergeQueue = true
		pr.QueueEntry = &githubtest.QueueEntry{State: raw, Position: number, Enqueuer: "merge-bot", EnqueuedAt: time.Date(2026, 3, 4, 5, number, 0, 0, time.UTC)}
		add(native{pr: pr, entry: ghEntryStates[raw], state: "open"})
	}
	for _, s := range []struct{ native, row string }{{"OPEN", "open"}, {"MERGED", "merged"}, {"CLOSED", "closed"}} {
		number++
		pr := ghPull(number)
		pr.State = s.native
		add(native{pr: pr, entry: "none", state: s.row})
	}
	c := f.Client(t, secret)
	prs := make([]int, 0, len(natives))
	for _, n := range natives {
		prs = append(prs, n.pr.Number)
	}
	page, err := ghmerge.ListTargets(t.Context(), c, ghRef(), ghRepoID, prs)
	if err != nil || len(page.Items) != len(natives) {
		t.Fatalf("ListTargets = (%d rows, %v), want %d", len(page.Items), err, len(natives))
	}
	for i, n := range natives {
		read, err := ghmerge.ReadTarget(t.Context(), c, ghRef(), n.pr.Number)
		if err != nil {
			t.Fatalf("ReadTarget(%d) = %v", n.pr.Number, err)
		}
		for name, row := range map[string]mergeRow{"list": githubTarget(page.Items[i]), "read": githubTarget(read)} {
			want := mergeRow{pr: n.pr.Number, state: n.state, head: n.pr.HeadSHA, queue: n.pr.MergeQueue, entry: n.entry, branch: n.pr.BaseRef}
			if e := n.pr.QueueEntry; e != nil {
				want.position, want.positionSet, want.enqueuedAt = e.Position, true, e.EnqueuedAt
			} else {
				want.position = ghmerge.PositionUnknown
			}
			holdTarget(t, name, row, want)
		}
	}
	t.Run("stacked", func(t *testing.T) {
		g := ghEstate(t)
		for p := 1; p <= 3; p++ {
			pr := ghPull(p)
			pr.Stack, pr.StackPosition, pr.HeadSHA = 1, p, "head-"+strconv.Itoa(p)
			if p > 1 {
				pr.BaseRef = "topic-" + strconv.Itoa(p-1)
			}
			pr.MergeQueue = p == 1
			g.Pulls.Add(ghRepo, pr)
		}
		read, err := ghmerge.ReadTarget(t.Context(), g.Client(t, secret), ghRef(), 3)
		if err != nil {
			t.Fatalf("ReadTarget = %v", err)
		}
		holdTarget(t, "stacked", githubTarget(read), mergeRow{pr: 3, state: "open", head: "head-3", queue: true, entry: "none", branch: "main", position: ghmerge.PositionUnknown})
	})
}

func testGitLabTargets(t *testing.T) {
	joined := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	// The active cars in id order, each its row value by car.rb:172-201:
	// the first passed car of its branch mergeable, a passed one behind it
	// waiting, a running pipeline checking, a failed one unmergeable, an
	// idle or stale car waiting.
	active := []struct {
		car   gitlabtest.Car
		entry string
	}{
		{gitlabtest.Car{IID: 1, Status: "fresh", PipelineStatus: "success", PipelineID: 501}, "mergeable"},
		{gitlabtest.Car{IID: 2, Status: "fresh", PipelineStatus: "success", PipelineID: 502}, "waiting"},
		{gitlabtest.Car{IID: 3, Status: "fresh", PipelineStatus: "running", PipelineID: 503}, "checking"},
		{gitlabtest.Car{IID: 4, Status: "fresh", PipelineStatus: "failed", PipelineID: 504}, "unmergeable"},
		{gitlabtest.Car{IID: 5, Status: "idle"}, "waiting"},
		{gitlabtest.Car{IID: 6, Status: "stale", PipelineStatus: "canceling", PipelineID: 506}, "waiting"},
	}
	var mrs []gitlabtest.MergeRequest
	for i := 1; i <= 10; i++ {
		mrs = append(mrs, glOpened(i))
	}
	mrs[7].State = "merged"
	mrs[9].State = "closed"
	mrs[6].TargetBranch = "release"
	f := glTrained(t, true, mrs...)
	// A car behind a merged one is effectively first (car.rb:194-197), and
	// a merging car stands on another branch, so main's first car can merge.
	f.Merge.AddCar(glRepoID, &gitlabtest.Car{IID: 8, Status: "merged", PipelineStatus: "success", PipelineID: 508, CreatedAt: joined, MergedAt: joined.Add(time.Hour), Duration: 3600})
	f.Merge.AddCar(glRepoID, &gitlabtest.Car{IID: 7, Status: "merging", PipelineStatus: "success", PipelineID: 507, CreatedAt: joined})
	for i := range active {
		active[i].car.CreatedAt = joined.Add(time.Duration(i+1) * time.Minute)
		f.Merge.AddCar(glRepoID, &active[i].car)
	}
	c := f.Client(t, secret)
	page, err := glmerge.ListTargets(t.Context(), c, glRef(), glRepoID, []int{7, 8, 9, 10})
	if err != nil || len(page.Items) != 10 {
		t.Fatalf("ListTargets = (%d rows, %v), want 10", len(page.Items), err)
	}
	wants := make([]mergeRow, 0, 10)
	for i, a := range active {
		wants = append(wants, mergeRow{pr: a.car.IID, state: "open", queue: true, entry: a.entry, branch: "main", position: i + 1, positionSet: true, enqueuedAt: a.car.CreatedAt})
	}
	wants = append(wants,
		mergeRow{pr: 7, state: "open", queue: true, entry: "merging", branch: "release", position: glmerge.PositionUnknown, enqueuedAt: joined},
		mergeRow{pr: 8, state: "merged", queue: true, entry: "none", branch: "main", position: glmerge.PositionUnknown, enqueuedAt: joined},
		mergeRow{pr: 9, state: "open", head: glHead, queue: true, entry: "none", position: glmerge.PositionUnknown},
		mergeRow{pr: 10, state: "closed", head: glHead, queue: true, entry: "none", position: glmerge.PositionUnknown},
	)
	for i, w := range wants {
		holdTarget(t, "list", gitlabTarget(page.Items[i]), w)
		read, err := glmerge.ReadTarget(t.Context(), c, glRef(), w.pr)
		if err != nil {
			t.Fatalf("ReadTarget(%d) = %v", w.pr, err)
		}
		holdTarget(t, "read", gitlabTarget(read), w)
	}
	t.Run("no_train", func(t *testing.T) {
		g := glTrained(t, false, glOpened(1))
		read, err := glmerge.ReadTarget(t.Context(), g.Client(t, secret), glRef(), 1)
		if err != nil {
			t.Fatalf("ReadTarget = %v", err)
		}
		holdTarget(t, "no_train", gitlabTarget(read), mergeRow{pr: 1, state: "open", head: glHead, entry: "none", position: glmerge.PositionUnknown})
	})
}

func holdTarget(t *testing.T, how string, got, want mergeRow) {
	t.Helper()
	if got.pr != want.pr || got.state != want.state || got.head != want.head || got.queue != want.queue ||
		got.entry != want.entry || got.branch != want.branch || got.positionSet != want.positionSet || got.position != want.position ||
		!got.enqueuedAt.Equal(want.enqueuedAt) {
		t.Errorf("%s !%d = %+v, want %+v", how, want.pr, got, want)
	}
}

func testOutcomes(t *testing.T) {
	const async = "PUT /repos/octo/widgets/pulls/1/merge-async"
	request := ghmerge.Request{RepoForgeID: ghRepoID, HeadSHA: ghHead, BaseRef: "main", Queue: true}
	for name, tc := range map[string]struct {
		set    func(*githubtest.PullRequest)
		answer string
		want   string
		status int
		merge  bool
	}{
		"status_merged": {set: func(p *githubtest.PullRequest) { p.State = "MERGED" }, want: "merged"},
		"status_enqueued": {set: func(p *githubtest.PullRequest) {
			p.QueueEntry = &githubtest.QueueEntry{State: "MERGEABLE", Position: 1}
		}, want: "enqueued"},
		"status_armed":   {set: func(p *githubtest.PullRequest) { p.AutoMerge = true }, want: "armed"},
		"status_open":    {want: "not queued"},
		"status_closed":  {set: func(p *githubtest.PullRequest) { p.State = "CLOSED" }, want: "not queued"},
		"merge_accepted": {merge: true, want: "accepted"},
		"merge_merged":   {merge: true, status: 200, answer: `{"status":"merged","details":{"message":"merged"}}`, want: "merged"},
		"merge_enqueued": {merge: true, status: 200, answer: `{"status":"enqueued","details":{"message":"queued"}}`, want: "enqueued"},
		"merge_refused":  {merge: true, status: 400, answer: `{"status":"failed","details":{"message":"Pull request is not mergeable"}}`, want: "refused"},
		"merge_unknown":  {merge: true, status: 500, answer: `{"message":"Server Error"}`, want: "unknown"},
	} {
		t.Run("github_"+name, func(t *testing.T) {
			f := ghEstate(t)
			pr := ghPull(1)
			pr.MergeQueue = true
			if tc.set != nil {
				tc.set(pr)
			}
			f.Pulls.Add(ghRepo, pr)
			if tc.answer != "" {
				f.Answer(async, tc.status, nil, tc.answer)
			}
			c := f.Client(t, secret)
			var out ghmerge.Outcome
			var err error
			if tc.merge {
				out, err = ghmerge.Merge(t.Context(), c, ghRef(), 1, request)
			} else {
				out, err = ghmerge.Status(t.Context(), c, ghRef(), 1, ghRepoID, "")
			}
			holdOutcome(t, githubOutcome(out), err, tc.want)
		})
	}
	for name, tc := range map[string]struct {
		set    func(*gitlabtest.MergeRequest)
		car    *gitlabtest.Car
		answer string
		want   string
		status int
		merge  bool
	}{
		"status_enqueued":   {car: &gitlabtest.Car{IID: 1, Status: "idle"}, want: "enqueued"},
		"status_car_merged": {set: func(m *gitlabtest.MergeRequest) { m.State = "merged" }, car: &gitlabtest.Car{IID: 1, Status: "merged"}, want: "merged"},
		"status_merged":     {set: func(m *gitlabtest.MergeRequest) { m.State = "merged" }, want: "merged"},
		"status_armed":      {set: func(m *gitlabtest.MergeRequest) { m.AutoMerge = true }, want: "armed"},
		"status_open":       {want: "not queued"},
		"status_closed":     {set: func(m *gitlabtest.MergeRequest) { m.State = "closed" }, want: "not queued"},
		"merge_enqueued":    {merge: true, want: "enqueued"},
		"merge_refused":     {merge: true, status: http.StatusConflict, answer: `{"message":"Merge request is already set to Auto-Merge"}`, want: "refused"},
		"merge_unknown":     {merge: true, status: http.StatusInternalServerError, answer: `{"message":"500 Internal Server Error"}`, want: "unknown"},
	} {
		t.Run("gitlab_"+name, func(t *testing.T) {
			mr := glOpened(1)
			if tc.set != nil {
				tc.set(&mr)
			}
			f := glTrained(t, true, mr)
			if tc.car != nil {
				f.Merge.AddCar(glRepoID, tc.car)
			}
			if tc.answer != "" {
				f.Answer("POST /projects/7/merge_trains/merge_requests/1", tc.status, http.Header{"Content-Type": {"application/json"}}, tc.answer)
			}
			c := f.Client(t, secret, forgeapi.WithMutationInterval(0))
			var out glmerge.Outcome
			var err error
			if tc.merge {
				out, err = glmerge.Merge(t.Context(), c, glRef(), 1, glmerge.Request{RepoForgeID: glRepoID, HeadSHA: glHead, BaseRef: "main"})
			} else {
				out, err = glmerge.Status(t.Context(), c, glRef(), 1, glRepoID)
			}
			holdOutcome(t, gitlabOutcome(out), err, tc.want)
		})
	}
}

// holdOutcome holds a write's or status read's answer to the row value want,
// a refusal carried with its reason.
func holdOutcome(t *testing.T, got mergeRow, err error, want string) {
	t.Helper()
	if err != nil || got.outcome != want {
		t.Fatalf("outcome = (%q, %v), want %q", got.outcome, err, want)
	}
	if want == "refused" && !got.refusalSet {
		t.Errorf("a refused outcome carries no refusal")
	}
}

func ghRef() forgeapi.RepoRef {
	return forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: ghRepo, DisplayPath: ghRepo}
}

func glRef() forgeapi.RepoRef {
	return forgeapi.RepoRef{Family: forgeapi.FamilyGitLab, Selector: "group/app"}
}

// ghEstate is a github.com fake holding ghRepo, the token's account its
// admin with every scope the alert reads need.
func ghEstate(t *testing.T) *githubtest.Fake {
	t.Helper()
	f := githubtest.New(t, forgeapi.ProductGitHubCom)
	f.SetUser(&githubtest.User{ID: 42, Login: "octo-user", Scopes: []string{"repo", "security_events"}})
	f.AddRepo(&githubtest.Repo{ID: ghRepoID, Owner: forgeapi.Owner{ForgeID: 9, Login: "octo", Kind: forgeapi.OwnerOrg}, Name: "widgets", DefaultBranch: "main", Push: true, Admin: true, Private: true, MergeCommit: true})
	return f
}

func ghPull(n int) *githubtest.PullRequest {
	return &githubtest.PullRequest{Number: n, State: "OPEN", HeadSHA: ghHead, BaseRef: "main", HeadRef: "topic-" + strconv.Itoa(n), Title: "Change " + strconv.Itoa(n)}
}

// glEstate is a fake GitLab holding group/app and group/lib in group.
func glEstate(t *testing.T) *gitlabtest.Fake {
	t.Helper()
	f := gitlabtest.New(t)
	f.Add(gitlabtest.Namespace{ID: 3, Path: "group", Name: "group", Kind: forgeapi.OwnerOrg})
	f.AddProject(&gitlabtest.Project{ID: glRepoID, Path: "group/app", Name: "app", Visibility: "private", AccessLevel: 40})
	f.AddProject(&gitlabtest.Project{ID: 8, Path: "group/lib", Name: "lib", Visibility: "private", AccessLevel: 40})
	return f
}

// glTrained is a fake GitLab holding group/app, its merge trains on where
// trains is set, with mrs.
func glTrained(t *testing.T, trains bool, mrs ...gitlabtest.MergeRequest) *gitlabtest.Fake {
	t.Helper()
	f := gitlabtest.New(t)
	f.AddProject(&gitlabtest.Project{ID: glRepoID, Path: "group/app", Name: "app", Visibility: "private", AccessLevel: 40, MergeTrains: trains})
	for i := range mrs {
		f.MergeRequests.Add(glRepoID, &mrs[i])
	}
	return f
}

func glOpened(iid int) gitlabtest.MergeRequest {
	return gitlabtest.MergeRequest{
		IID: iid, Title: "change " + strconv.Itoa(iid), State: "opened", SourceBranch: "topic-" + strconv.Itoa(iid),
		TargetBranch: "main", HeadSHA: glHead, Mergeable: true, PipelineStatus: "SUCCESS",
	}
}

// ghRecords are the alert records of testdata file name.
func ghRecords(t *testing.T, name string) []map[string]any {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(root, "github/security/testdata", name))
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	var out []map[string]any
	if body[0] == '{' {
		var one map[string]any
		err = json.Unmarshal(body, &one)
		out = append(out, one)
	} else {
		err = json.Unmarshal(body, &out)
	}
	if err != nil || len(out) == 0 {
		t.Fatalf("Setup: %s: %v", name, err)
	}
	return out
}

func clone(t *testing.T, r map[string]any) map[string]any {
	t.Helper()
	body, err := json.Marshal(r)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	return out
}

// dig is the value at the dotted path in r, nil where any step is missing.
func dig(r map[string]any, path string) any {
	var v any = r
	for step := range strings.SplitSeq(path, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[step]
	}
	return v
}

// put sets the dotted path in r, the steps before it already maps.
func put(r map[string]any, path string, v any) {
	steps := strings.Split(path, ".")
	m := r
	for _, s := range steps[:len(steps)-1] {
		m = m[s].(map[string]any)
	}
	m[steps[len(steps)-1]] = v
}

func str(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	case bool:
		return strconv.FormatBool(x)
	}
	return ""
}

// label names v in a case name.
func label(v any) string {
	if v == nil {
		return "null"
	}
	return str(v)
}

func num(v any) int {
	if x, ok := v.(float64); ok {
		return int(x)
	}
	return 0
}

func at(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	return v
}

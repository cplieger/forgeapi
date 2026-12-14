package security

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Filter narrows [ListFindings] with GitHub's own list filters, each sent
// as GitHub spells it and meaning what GitHub documents for its class
// (https://docs.github.com/en/rest/code-scanning/code-scanning#list-code-scanning-alerts-for-a-repository,
// https://docs.github.com/en/rest/dependabot/alerts#list-dependabot-alerts-for-a-repository,
// https://docs.github.com/en/rest/secret-scanning/secret-scanning#list-secret-scanning-alerts-for-a-repository).
// The zero Filter lists open findings. A class's own filter set on a call
// of another class is refused [forgeapi.CodeRequestInvalid] before any
// request.
type Filter struct {
	// Assignee is GitHub's assignee filter: a login, or GitHub's "*" for
	// any assignee and "none" for none.
	Assignee string
	// States are the states listed, open where empty: code scanning takes
	// one of open, dismissed and fixed, secret scanning one of open and
	// resolved, Dependabot any of open, dismissed, fixed and auto-dismissed.
	States     []State
	Code       CodeFilter
	Dependabot DependabotFilter
	Secret     SecretFilter
}

// CodeFilter is code scanning's own filters.
type CodeFilter struct {
	ToolName string
	ToolGUID string
	// Ref is the Git reference whose analysis is listed, the default
	// branch's where empty.
	Ref string
	// Severity is GitHub's spelling: critical, high, medium, low, warning,
	// note or error.
	Severity string
	// PR lists the alerts of a pull request's analysis, none where 0.
	PR int
}

// DependabotFilter is Dependabot's own filters, each list matching any of
// its members.
type DependabotFilter struct {
	// EPSSPercentage is GitHub's exploit-prediction filter: a number, a
	// range "n..m", or a comparison such as ">=0.5".
	EPSSPercentage string
	Ecosystems     []string
	Packages       []string
	Manifests      []string
	Severities     []Severity
	Relationships  []Relationship
	Classes        []AdvisoryClass
	Scope          DependencyScope
	// HasPatch lists only alerts with a fixed version.
	HasPatch bool
}

// SecretFilter is secret scanning's own filters, each list matching any of
// its members.
type SecretFilter struct {
	Types      []string
	Providers  []string
	Validities []Validity
	// Bypassed lists bypassed or other alerts, either where FlagUnknown.
	Bypassed Flag
	// PubliclyLeaked and MultiRepo list only alerts carrying the mark.
	PubliclyLeaked bool
	MultiRepo      bool
}

// The GitHub spellings each filter sends.
var (
	stateNames         = names(states)
	severityNames      = names(severities)
	relationshipNames  = names(relationships)
	advisoryClassNames = names(advisoryClasses)
	scopeNames         = names(scopes)
	validityNames      = names(validities)
)

// names is table's members by their spelling.
func names[T comparable](table map[string]T) map[T]string {
	out := make(map[T]string, len(table))
	for name, v := range table {
		out[v] = name
	}
	return out
}

// member is one filter value an instance serves only from a GHES floor,
// "" for none ever.
type member struct {
	key   string
	floor seam.Words
}

// The filter members a GHES instance serves only from its floor
// (GitHub's REST descriptions for enterprise-server 3.19 to 3.23).
var (
	memberDependabotAssignee = member{keyAssignee, seam.Say("3.21")}
	memberDependabotClass    = member{"classification", seam.Say("3.21")}
	memberRelationship       = member{"relationship", seam.Say("")}
	memberSecretAssignee     = member{keyAssignee, seam.Say("3.20")}
	memberProviders          = member{"providers", seam.Say("3.22")}
	memberBypassed           = member{"is_bypassed", seam.Say("3.22")}
)

// keyAssignee is the assignee filter and member of the Dependabot and
// secret routes; code scanning's is plural.
const keyAssignee = "assignee"

// builder is a list query in the making: the members set, those a GHES
// instance serves only from a floor, and whether a value had no spelling.
type builder struct {
	q       url.Values
	floored []member
	bad     bool
}

// set sends value under key where it is not empty, and reports whether it
// sent it.
func (b *builder) set(key, value string) bool {
	b.bad = b.bad || value == unspelled
	if value == "" {
		return false
	}
	b.q.Set(key, value)
	return true
}

// setFloored sends value under m's key where it is not empty, with m's
// floor.
func (b *builder) setFloored(m member, value string) {
	if b.set(m.key, value) {
		b.floored = append(b.floored, m)
	}
}

// only is a filter's true, empty for false.
func only(on bool) string {
	if on {
		return valueTrue
	}
	return ""
}

// query is f as class's list query, with the members it uses that a GHES
// instance serves only from a floor, or the refusal of a filter the class
// does not take.
func (f *Filter) query(class Class) (url.Values, []member, error) {
	states, err := f.states(class)
	if err != nil {
		return nil, nil, err
	}
	b := &builder{q: class.query()}
	b.q.Set("state", states)
	switch class {
	case ClassCode:
		err = f.code(b)
	case ClassDependency:
		err = f.dependabot(b)
	case ClassSecret:
		err = f.secret(b)
	case ClassUnknown:
	}
	switch {
	case err != nil:
		return nil, nil, err
	case b.bad:
		return nil, nil, seam.Invalid(seam.Say("a filter value this class's list has no spelling for"))
	}
	return b.q, b.floored, nil
}

func (f *Filter) code(b *builder) error {
	if f.Dependabot.set() || f.Secret.set() {
		return seam.Invalid(seam.Say("a code-scanning list takes no Dependabot or secret-scanning filter"))
	}
	b.set("assignees", f.Assignee)
	b.set("tool_name", f.Code.ToolName)
	b.set("tool_guid", f.Code.ToolGUID)
	b.set("ref", f.Code.Ref)
	b.set("severity", f.Code.Severity)
	if f.Code.PR > 0 {
		b.set("pr", strconv.Itoa(f.Code.PR))
	}
	return nil
}

func (f *Filter) dependabot(b *builder) error {
	if f.Code != (CodeFilter{}) || f.Secret.set() {
		return seam.Invalid(seam.Say("a Dependabot list takes no code-scanning or secret-scanning filter"))
	}
	d := &f.Dependabot
	b.setFloored(memberDependabotAssignee, f.Assignee)
	b.set("ecosystem", strings.Join(d.Ecosystems, ","))
	b.set("package", strings.Join(d.Packages, ","))
	b.set("manifest", strings.Join(d.Manifests, ","))
	b.set("severity", spelled(d.Severities, severityNames))
	b.setFloored(memberRelationship, spelled(d.Relationships, relationshipNames))
	b.setFloored(memberDependabotClass, spelled(d.Classes, advisoryClassNames))
	b.set("epss_percentage", d.EPSSPercentage)
	b.set("scope", scopeNames[d.Scope])
	if d.HasPatch {
		b.set("has", "patch")
	}
	return nil
}

func (f *Filter) secret(b *builder) error {
	if f.Code != (CodeFilter{}) || f.Dependabot.set() {
		return seam.Invalid(seam.Say("a secret-scanning list takes no code-scanning or Dependabot filter"))
	}
	sf := &f.Secret
	b.setFloored(memberSecretAssignee, f.Assignee)
	b.set("secret_type", strings.Join(sf.Types, ","))
	b.setFloored(memberProviders, strings.Join(sf.Providers, ","))
	b.set("validity", spelled(sf.Validities, validityNames))
	b.setFloored(memberBypassed, map[Flag]string{FlagYes: valueTrue, FlagNo: "false"}[sf.Bypassed])
	b.set("is_publicly_leaked", only(sf.PubliclyLeaked))
	b.set("is_multi_repo", only(sf.MultiRepo))
	return nil
}

// states is f's States as class's state filter, open where none.
func (f *Filter) states(class Class) (string, error) {
	served := map[Class][]State{
		ClassCode:       {StateOpen, StateDismissed, StateFixed},
		ClassDependency: {StateOpen, StateDismissed, StateFixed, StateAutoDismissed},
		ClassSecret:     {StateOpen, StateResolved},
	}[class]
	if len(f.States) == 0 {
		return stateNames[StateOpen], nil
	}
	if len(f.States) > 1 && class != ClassDependency {
		return "", seam.Invalid(seam.Say("this class's list filters by one state"))
	}
	for _, s := range f.States {
		if !slices.Contains(served, s) {
			return "", seam.Invalid(seam.Say("a state this class's list does not filter by"))
		}
	}
	return spelled(f.States, stateNames), nil
}

func (d *DependabotFilter) set() bool {
	return len(d.Ecosystems)+len(d.Packages)+len(d.Manifests)+len(d.Severities)+len(d.Relationships)+len(d.Classes) > 0 ||
		d.EPSSPercentage != "" || d.Scope != ScopeUnknown || d.HasPatch
}

func (s *SecretFilter) set() bool {
	return len(s.Types)+len(s.Providers)+len(s.Validities) > 0 || s.Bypassed != FlagUnknown || s.PubliclyLeaked || s.MultiRepo
}

// spelled is values in GitHub's spelling, comma separated, "!" where one
// has none, which [Filter.query] refuses.
func spelled[T comparable](values []T, spelling map[T]string) string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		name, ok := spelling[v]
		if !ok {
			return unspelled
		}
		out = append(out, name)
	}
	return strings.Join(out, ",")
}

// unspelled marks a filter value GitHub has no spelling for.
const unspelled = "!"

// requireMembers refuses a filter member below its GHES floor, with
// nothing of the list sent.
func requireMembers(ctx context.Context, x *seam.Conn, members []member) error {
	for _, m := range members {
		if err := x.RequireMember(ctx, opListFindings, m.floor); err != nil {
			return err
		}
	}
	return nil
}

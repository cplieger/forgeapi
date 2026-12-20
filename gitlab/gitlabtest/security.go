package gitlabtest

import (
	"cmp"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Vulnerability is one finding a [Security] holds, in GitLab's GraphQL
// spellings (gitlab-src ee/app/graphql/types/vulnerability_type.rb).
type Vulnerability struct {
	DetectedAt  time.Time
	UpdatedAt   time.Time
	ConfirmedAt time.Time
	// DueDate is answered as a date, null where zero.
	DueDate time.Time
	// Project is the full path of the project it was found in.
	Project string
	Title   string
	// Severity, State and ReportType are the enums' values: "HIGH",
	// "DETECTED", "SAST".
	Severity   string
	State      string
	ReportType string
	Scanner    string
	// PrimaryID and PrimaryName are the primary identifier's externalId
	// and name.
	PrimaryID   string
	PrimaryName string
	// File, Image, Package, PackageVersion, Host and RequestPath fill the
	// report type's location
	// (ee/app/graphql/types/vulnerability_location_type.rb:19-39).
	Host           string
	RequestPath    string
	File           string
	Image          string
	Package        string
	PackageVersion string
	// TokenStatus is findingTokenStatus.status, "ACTIVE" or "INACTIVE",
	// answered as null where empty.
	TokenStatus string
	// ResolvedAt and DismissedAt are answered as null where zero.
	ResolvedAt  time.Time
	DismissedAt time.Time
	// ConfirmedBy, ResolvedBy and DismissedBy are usernames, null where
	// empty.
	ConfirmedBy     string
	ResolvedBy      string
	DismissedBy     string
	DismissalReason string
	StateComment    string
	ID              int64
	StartLine       int
	EndLine         int
	// Hidden is a finding the account's role may not read: dropped from a
	// page after paging, still counted by the scope's count, and a 403 to
	// the REST read.
	Hidden bool
}

// Security is the instance's vulnerabilities and the access its answers
// reproduce: the GraphQL findings documents and GET /vulnerabilities/:id.
type Security struct {
	// AfterPage, where set, runs after each findings page is answered, its
	// page number from 0, with no lock held: a test changes the state
	// between two pages of one walk there.
	AfterPage func(page int)
	f         *Fake
	vulns     []Vulnerability
	// dashboard is the project paths on the account's instance security
	// dashboard.
	dashboard []string
	// pageSize is the page's size, the document's own first where 0.
	pageSize    int
	writeGrant  bool
	belowTier   bool
	fineGrained bool
	tokenRead   bool
}

// Add adds a copy of v, its id the next of the fake's where zero.
func (s *Security) Add(v *Vulnerability) {
	held := *v
	if held.ID == 0 {
		held.ID = s.f.nextID()
	}
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.vulns = append(s.vulns, held)
}

// Set replaces finding id's state, the zero id a no-op.
func (s *Security) Set(id int64, state string) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	if i := slices.IndexFunc(s.vulns, func(v Vulnerability) bool { return v.ID == id }); i >= 0 {
		s.vulns[i].State = state
	}
}

// Delete removes finding id.
func (s *Security) Delete(id int64) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.vulns = slices.DeleteFunc(s.vulns, func(v Vulnerability) bool { return v.ID == id })
}

// SetPageSize makes each findings page n findings, below the document's
// own size, so a walk of a few findings takes several pages.
func (s *Security) SetPageSize(n int) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.pageSize = n
}

// SetBelowUltimate answers as an instance or scope below Ultimate: no node
// (gitlab-src ee/app/graphql/resolvers/vulnerabilities_resolver.rb:234) and
// a null count (ee/app/policies/ee/project_policy.rb, the
// security_dashboard rule).
func (s *Security) SetBelowUltimate(below bool) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.belowTier = below
}

// SetFineGrained answers as to a fine-grained token, granted Vulnerability:
// Read where read: the count and every token status null, since their types
// declare no fine-grained directive
// (gitlab-src lib/gitlab/graphql/authz/granular_scope_authorization.rb:68-71,
// config/authz/graphql/authorization_todo.txt), and each node kept only with
// the grant (ee/app/graphql/types/vulnerability_type.rb:13-15).
func (s *Security) SetFineGrained(fineGrained, read bool) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.fineGrained, s.tokenRead = fineGrained, read
}

// SetDashboard puts the projects at paths on the account's instance
// security dashboard (ee/app/models/instance_security_dashboard.rb:31-43).
func (s *Security) SetDashboard(paths ...string) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.dashboard = slices.Clone(paths)
}

// SetWriteGrant grants a fine-grained token the state writes'
// permissions; without it a fine-grained token's write is denied.
func (s *Security) SetWriteGrant(granted bool) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.writeGrant = granted
}

// The cursor prefix of a findings page, and the member names the
// documents repeat.
const (
	cursorPrefix = "page:"
	keyCode      = "code"
	keyVersion   = "version"
	// keyExtensions is a GraphQL error entry's extensions member.
	keyExtensions = "extensions"
	// rootInstance marks a document read at the query's root.
	rootInstance = "instance"
	keyVulns     = "vulnerabilities"
	keyTypeName  = "typeName"
	stateDismiss = "DISMISSED"
)

// fieldFloor is each Vulnerability field a document may select with the
// release that adds it, read in ee/app/graphql/types/vulnerability_type.rb
// at each tag and absent at the one before: an instance older answers the
// document as graphql-ruby's FieldsAreDefinedOnType rule does.
var fieldFloor = []struct{ field, floor string }{
	{"cvss", "16.9"}, {"findingTokenStatus", "18.1"}, {"mergeRequests", "18.4"}, {"dueDate", "18.11"},
}

// document answers a findings document: the scope's count and one page of
// its vulnerabilities of the document's states and report types.
func (s *Security) document(w http.ResponseWriter, req *docRequest) {
	f := s.f
	root := keyProject
	switch {
	case strings.Contains(req.Query, "group(fullPath:"):
		root = kindGroup
	case strings.Contains(req.Query, "instanceSecurityDashboard"):
		root = rootInstance
	}
	f.mu.Lock()
	if refused := s.schema(req, root); refused != nil {
		f.mu.Unlock()
		send(w, map[string]any{keyErrors: refused})
		return
	}
	if root == rootInstance {
		s.instance(w, req)
		return
	}
	scope, inScope := s.scope(root == kindGroup, req.Variables.FullPath)
	if scope == nil {
		f.mu.Unlock()
		// gitlab-src lib/gitlab/graphql/loaders/full_path_model_loader.rb: a
		// path that names nothing visible answers null, with no error entry.
		send(w, map[string]any{keyData: map[string]any{root: nil}})
		return
	}
	page := s.page(scope, inScope, req)
	after := s.AfterPage
	f.mu.Unlock()
	send(w, map[string]any{keyData: map[string]any{root: scope}})
	if after != nil {
		after(page)
	}
}

// instance answers a dashboard document at the query's root; f.mu is held
// and released.
func (s *Security) instance(w http.ResponseWriter, req *docRequest) {
	scope := map[string]any{}
	page := s.page(scope, func(p string) bool { return slices.Contains(s.dashboard, p) }, req)
	after := s.AfterPage
	s.f.mu.Unlock()
	send(w, map[string]any{keyData: map[string]any{
		"instanceSecurityDashboard": map[string]any{"vulnerabilitySeveritiesCount": scope["vulnerabilitySeveritiesCount"]},
		keyVulns:                    scope[keyVulns],
	}})
	if after != nil {
		after(page)
	}
}

// page fills scope with its count and the page after req's cursor of the
// findings inScope holds, and answers the page's number; f.mu is held.
func (s *Security) page(scope map[string]any, inScope func(string) bool, req *docRequest) int {
	types, wanted := literal(req.Query, "reportType: ["), literal(req.Query, "state: [")
	var matched []*Vulnerability
	for i := range s.vulns {
		v := &s.vulns[i]
		if inScope(v.Project) && slices.Contains(types, v.ReportType) && slices.Contains(wanted, v.State) {
			matched = append(matched, v)
		}
	}
	size := cmp.Or(s.pageSize, 50)
	from := 0
	if req.Variables.After != nil {
		from, _ = strconv.Atoi(strings.TrimPrefix(*req.Variables.After, cursorPrefix))
	}
	from, to := seam.Span{Skip: from, Take: size}.In(len(matched))
	nodes := []any{}
	readable := !s.belowTier && (!s.fineGrained || s.tokenRead)
	for _, v := range matched[from:to] {
		if readable && !v.Hidden {
			nodes = append(nodes, s.node(v, req.Query))
		}
	}
	var count any
	if !s.belowTier && !s.fineGrained {
		count = severities(matched)
	}
	scope["vulnerabilitySeveritiesCount"] = count
	scope[keyVulns] = map[string]any{
		keyNodes:    nodes,
		keyPageInfo: map[string]any{keyHasNextPage: to < len(matched), "endCursor": cursorPrefix + strconv.Itoa(to)},
	}
	return from / size
}

// schema is the error entries graphql-ruby 2.6.10's static validation
// answers a document naming what this instance's schema lacks, nil where
// it names nothing missing; f.mu is held.
func (s *Security) schema(req *docRequest, root string) []any {
	var out []any
	md := s.f.metadata
	parent := "Project"
	switch root {
	case kindGroup:
		parent = "Group"
	case rootInstance:
		parent = "Query"
	}
	if !md.enterprise {
		// Community Edition declares neither field
		// (gitlab-src ee/app/graphql/ee/types/project_type.rb, group_type.rb), and
		// $after is used only below the missing field, which is never visited
		// (lib/graphql/static_validation/rules/fields_are_defined_on_type.rb:20,
		// variables_are_used_and_defined.rb:131-139).
		fields := []string{"vulnerabilitySeveritiesCount", keyVulns}
		if root == rootInstance {
			fields = []string{"instanceSecurityDashboard", keyVulns}
		}
		for _, field := range fields {
			out = append(out, undefined(field, parent))
		}
		return append(out, map[string]any{
			keyMessage:    "Variable $after is declared by " + req.OperationName + " but not used",
			keyExtensions: map[string]any{keyCode: "variableNotUsed", "variableName": "after"},
		})
	}
	for _, ff := range fieldFloor {
		if strings.Contains(req.Query, " "+ff.field+" ") && !atLeast(md.version, ff.floor) {
			out = append(out, undefined(ff.field, "Vulnerability"))
		}
	}
	if slices.Contains(literal(req.Query, "reportType: ["), "CONTAINER_SCANNING_FOR_REGISTRY") && !atLeast(md.version, "17.1") {
		// ee/app/models/concerns/ee/enums/vulnerability.rb at v17.0.0-ee
		// lacks the type; the message is enum.rb:185's, as SARIF's below.
		out = append(out, map[string]any{
			keyMessage:    `Expected "CONTAINER_SCANNING_FOR_REGISTRY" to be one of: SAST, DEPENDENCY_SCANNING, CONTAINER_SCANNING, DAST, SECRET_DETECTION, COVERAGE_FUZZING, API_FUZZING, CLUSTER_IMAGE_SCANNING, GENERIC`,
			keyExtensions: map[string]any{keyCode: "argumentLiteralsIncompatible", keyTypeName: "CoercionError"},
		})
	}
	if slices.Contains(literal(req.Query, "reportType: ["), "SARIF") && !atLeast(md.version, "18.11") {
		// lib/graphql/schema/enum.rb:185, raised through
		// argument_literals_are_compatible.rb:30-37.
		out = append(out, map[string]any{
			keyMessage:    `Expected "SARIF" to be one of: SAST, DEPENDENCY_SCANNING, CONTAINER_SCANNING, DAST, SECRET_DETECTION, COVERAGE_FUZZING, API_FUZZING, CLUSTER_IMAGE_SCANNING, CONTAINER_SCANNING_FOR_REGISTRY, GENERIC`,
			keyExtensions: map[string]any{keyCode: "argumentLiteralsIncompatible", keyTypeName: "CoercionError"},
		})
	}
	return out
}

// undefined is FieldsAreDefinedOnTypeError's entry for field on parent
// (lib/graphql/static_validation/rules/fields_are_defined_on_type_error.rb:15-29).
func undefined(field, parent string) map[string]any {
	return map[string]any{
		keyMessage:    "Field '" + field + "' doesn't exist on type '" + parent + "'",
		keyExtensions: map[string]any{keyCode: "undefinedField", keyTypeName: parent, "fieldName": field},
	}
}

// scope is the project or group record a document addresses and the test
// of a project path inside it, nil where none is visible; f.mu is held. A
// path is looked up ignoring case
// (gitlab-src lib/gitlab/graphql/loaders/full_path_model_loader.rb:14,29).
func (s *Security) scope(group bool, path string) (record map[string]any, holds func(string) bool) {
	f := s.f
	if group {
		i := slices.IndexFunc(f.namespaces, func(ns Namespace) bool {
			return ns.Kind == forgeapi.OwnerOrg && strings.EqualFold(ns.Path, path)
		})
		if i < 0 {
			return nil, nil
		}
		ns := f.namespaces[i]
		return map[string]any{keyID: "gid://gitlab/Group/" + strconv.FormatInt(ns.ID, 10), keyDocPath: ns.Path}, func(p string) bool {
			return strings.HasPrefix(p, ns.Path+"/")
		}
	}
	i := slices.IndexFunc(f.projects, func(p Project) bool { return strings.EqualFold(p.Path, path) })
	if i < 0 {
		return nil, nil
	}
	p := f.projects[i]
	return map[string]any{keyID: "gid://gitlab/Project/" + strconv.FormatInt(p.ID, 10), keyDocPath: p.Path}, func(at string) bool { return at == p.Path }
}

// severities is the count's six fields, each fallback 0
// (gitlab-src ee/app/graphql/types/vulnerability_severities_count_type.rb).
func severities(vs []*Vulnerability) map[string]any {
	out := map[string]any{"critical": 0, "high": 0, "medium": 0, "low": 0, "info": 0, "unknown": 0}
	for _, v := range vs {
		k := strings.ToLower(v.Severity)
		n, _ := out[k].(int)
		out[k] = n + 1
	}
	return out
}

// node is v as a findings document selects it.
func (s *Security) node(v *Vulnerability, query string) map[string]any {
	f := s.f
	n := vulnState(v)
	maps.Copy(n, map[string]any{
		keyTitle: v.Title, "severity": v.Severity, "reportType": v.ReportType, "detectedAt": v.DetectedAt.Format(time.RFC3339),
		"webUrl":                  f.WebURL() + "/" + v.Project + "/-/security/vulnerabilities/" + strconv.FormatInt(v.ID, 10),
		"resolvedOnDefaultBranch": false, "presentOnDefaultBranch": true, "falsePositive": false,
		"scanner":           map[string]any{keyName: v.Scanner},
		"primaryIdentifier": map[string]any{"externalType": "cwe", "externalId": v.PrimaryID, keyName: v.PrimaryName, "url": nil},
		"identifiers":       []any{map[string]any{"externalType": "cwe", "externalId": v.PrimaryID, keyName: v.PrimaryName, "url": nil}},
		"project":           map[string]any{keyDocPath: v.Project},
		"location":          location(v),
		"issueLinks":        map[string]any{keyPageInfo: map[string]any{keyHasNextPage: false}, keyNodes: []any{}},
		"externalIssueLinks": map[string]any{
			keyPageInfo: map[string]any{keyHasNextPage: false}, keyNodes: []any{},
		},
	})
	if strings.Contains(query, " cvss ") {
		n["cvss"] = []any{}
	}
	if strings.Contains(query, " findingTokenStatus ") {
		// A null status is the resolver's answer where validity checks are
		// off and to every fine-grained token
		// (ee/app/graphql/resolvers/vulnerabilities/finding_token_status_resolver.rb).
		var status any
		if v.TokenStatus != "" && !s.fineGrained {
			status = map[string]any{"status": v.TokenStatus}
		}
		n["findingTokenStatus"] = status
	}
	if strings.Contains(query, " mergeRequests") {
		n["mergeRequests"] = map[string]any{keyPageInfo: map[string]any{keyHasNextPage: false}, keyNodes: []any{}}
	} else {
		n["mergeRequest"] = nil
	}
	if strings.Contains(query, " dueDate") {
		var due any
		if !v.DueDate.IsZero() {
			due = v.DueDate.Format(time.DateOnly)
		}
		n["dueDate"] = due
	}
	return n
}

// vulnState is v's state fields, as a findings node and a state write's
// payload select them.
func vulnState(v *Vulnerability) map[string]any {
	stamp := func(t time.Time) any {
		if t.IsZero() {
			return nil
		}
		return t.Format(time.RFC3339)
	}
	by := func(username string) any {
		if username == "" {
			return nil
		}
		return map[string]any{keyID: "gid://gitlab/User/1", keyUsername: username}
	}
	return map[string]any{
		keyID: "gid://gitlab/Vulnerability/" + strconv.FormatInt(v.ID, 10), keyState: v.State,
		"updatedAt": stamp(v.UpdatedAt), "confirmedAt": stamp(v.ConfirmedAt), "resolvedAt": stamp(v.ResolvedAt), "dismissedAt": stamp(v.DismissedAt),
		"confirmedBy": by(v.ConfirmedBy), "resolvedBy": by(v.ResolvedBy), "dismissedBy": by(v.DismissedBy),
		"stateComment": nullable(v.StateComment), "dismissalReason": nullable(v.DismissalReason),
	}
}

// location is v's location as its report type's location type answers
// it, the lines as Strings (ee/app/graphql/types/vulnerability_location_type.rb).
func location(v *Vulnerability) map[string]any {
	line := func(n int) any {
		if n == 0 {
			return nil
		}
		return strconv.Itoa(n)
	}
	dependency := map[string]any{"package": map[string]any{keyName: v.Package}, keyVersion: v.PackageVersion}
	switch v.ReportType {
	case "DEPENDENCY_SCANNING":
		return map[string]any{"file": v.File, "dependency": dependency}
	case "CONTAINER_SCANNING", "CONTAINER_SCANNING_FOR_REGISTRY", "CLUSTER_IMAGE_SCANNING":
		return map[string]any{"image": v.Image, "dependency": dependency}
	case "DAST", "API_FUZZING":
		return map[string]any{"hostname": v.Host, "path": v.RequestPath, "param": nil, "requestMethod": "GET"}
	case "GENERIC":
		return map[string]any{}
	}
	return map[string]any{"file": v.File, "startLine": line(v.StartLine), "endLine": line(v.EndLine)}
}

// literal is the enum values of the list literal after prefix in query.
func literal(query, prefix string) []string {
	_, rest, ok := strings.Cut(query, prefix)
	if !ok {
		return nil
	}
	list, _, _ := strings.Cut(rest, "]")
	var out []string
	for v := range strings.SplitSeq(list, ",") {
		out = append(out, strings.TrimSpace(v))
	}
	return out
}

// atLeast reports version, "19.6.3-ee", at or past floor, "18.11", by
// major and minor.
func atLeast(version, floor string) bool {
	parse := func(s string) (int, int) {
		major, rest, _ := strings.Cut(s, ".")
		minor, _, _ := strings.Cut(rest, ".")
		a, _ := strconv.Atoi(major)
		b, _ := strconv.Atoi(strings.SplitN(minor, "-", 2)[0])
		return a, b
	}
	vMajor, vMinor := parse(version)
	fMajor, fMinor := parse(floor)
	return vMajor > fMajor || vMajor == fMajor && vMinor >= fMinor
}

// readVulnerability answers GET /vulnerabilities/:id: the record looked up
// before access is checked, a missing one 404
// (gitlab-src ee/lib/api/vulnerabilities.rb:25-27,55-57,
// ee/lib/api/helpers/vulnerabilities_helpers.rb:6-14, lib/api/api.rb:156-157),
// as the entity exposes it (ee/lib/api/entities/vulnerability.rb:6-40).
func (s *Security) readVulnerability(w http.ResponseWriter, r *http.Request) {
	f := s.f
	id, _ := strconv.ParseInt(r.PathValue(keyID), 10, 64)
	f.mu.Lock()
	i := slices.IndexFunc(s.vulns, func(v Vulnerability) bool { return v.ID == id })
	var v Vulnerability
	if i >= 0 {
		v = s.vulns[i]
	}
	f.mu.Unlock()
	switch {
	case i < 0:
		apiError(w, http.StatusNotFound, "404 Not found")
		return
	case v.Hidden:
		forbidden(w)
		return
	}
	body, _ := json.Marshal(map[string]any{
		keyID: v.ID, keyTitle: v.Title, keyDescription: nil, keyState: strings.ToLower(v.State),
		"severity": strings.ToLower(v.Severity), "report_type": strings.ToLower(v.ReportType),
		"finding": map[string]any{keyName: v.Title}, "resolved_on_default_branch": false,
		keyCreatedAt: v.DetectedAt.Format(time.RFC3339), keyUpdatedAt: v.DetectedAt.Format(time.RFC3339),
	})
	raw(w, http.StatusOK, string(body))
}

// resourceError is GitLab's words for a node a mutation cannot reach or
// act on, and for a token without its scopes
// (gitlab-src lib/gitlab/graphql/authorize/authorize_resource.rb:10-11).
const resourceError = "The resource that you are attempting to access does not exist or you don't have permission to perform this action"

// writes is each state mutation's field and the state it sets
// (gitlab-src ee/app/graphql/ee/types/mutation_type.rb:180-183).
var writes = map[string]struct{ field, state, action string }{
	"VulnerabilityConfirm": {"vulnerabilityConfirm", "CONFIRMED", "Confirm"},
	"VulnerabilityResolve": {"vulnerabilityResolve", "RESOLVED", "Resolve"},
	"VulnerabilityDismiss": {"vulnerabilityDismiss", stateDismiss, "Dismiss"},
	"VulnerabilityRevert":  {"vulnerabilityRevertToDetected", "DETECTED", "Revert"},
}

// write answers a state mutation, each refusal raised with null data at the
// field: the token's api scope first (app/graphql/mutations/base_mutation.rb:24-35),
// a fine-grained grant (lib/gitlab/graphql/authz/granular_scope_authorization.rb:80-92),
// then the node (ee/app/graphql/mutations/concerns/mutations/vulnerability_state_transitions.rb:24-31).
// A finding already in the state is left as it is but for a dismissal
// (ee/app/services/vulnerabilities/base_state_transition_service.rb:15,
// ee/app/models/vulnerabilities/state_transition.rb:28-32).
func (s *Security) write(w http.ResponseWriter, req *docRequest) {
	f := s.f
	op := writes[req.OperationName]
	refuse := func(message string) {
		send(w, map[string]any{
			keyData:   map[string]any{op.field: nil},
			keyErrors: []any{map[string]any{keyMessage: message, "locations": []any{}, "path": []any{op.field}}},
		})
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.user != nil && len(f.user.Scopes) > 0 && !slices.Contains(f.user.Scopes, "api") {
		refuse(resourceError)
		return
	}
	if s.fineGrained && !s.writeGrant {
		// app/services/authz/tokens/authorize_granular_scopes_service.rb:13-20.
		refuse("Access denied: This operation requires a fine-grained personal access token with the following project permissions: [Vulnerability: " + op.action + "].")
		return
	}
	_, rest, _ := strings.Cut(req.Query, `id: "gid://gitlab/Vulnerability/`)
	number, _, _ := strings.Cut(rest, `"`)
	id, _ := strconv.ParseInt(number, 10, 64)
	i := slices.IndexFunc(s.vulns, func(v Vulnerability) bool { return v.ID == id })
	if i < 0 || s.vulns[i].Hidden {
		refuse(resourceError)
		return
	}
	v := &s.vulns[i]
	if v.State != op.state || op.state == stateDismiss {
		s.transition(v, op.state, req)
	}
	send(w, map[string]any{keyData: map[string]any{op.field: map[string]any{keyErrors: []any{}, "vulnerability": vulnState(v)}}})
}

// transition moves v to state as GitLab's services do
// (ee/app/services/vulnerabilities/confirm_service.rb:7-14,
// resolve_service.rb:9-25, dismiss_service.rb:21-31,
// revert_to_detected_service.rb:7-12): the state's own time and person
// set, the others the service names cleared; f.mu is held.
func (s *Security) transition(v *Vulnerability, state string, req *docRequest) {
	now, login := s.f.now(), ""
	if s.f.user != nil {
		login = s.f.user.Username
	}
	switch state {
	case "CONFIRMED":
		v.ConfirmedAt, v.ConfirmedBy = now, login
		v.ResolvedAt, v.ResolvedBy, v.DismissedAt, v.DismissedBy = time.Time{}, "", time.Time{}, ""
	case "RESOLVED":
		v.ResolvedAt, v.ResolvedBy = now, login
		v.ConfirmedAt, v.ConfirmedBy, v.DismissedAt, v.DismissedBy = time.Time{}, "", time.Time{}, ""
	case stateDismiss:
		v.DismissedAt, v.DismissedBy = now, login
	default:
		v.ConfirmedAt, v.ConfirmedBy, v.ResolvedAt, v.ResolvedBy, v.DismissedAt, v.DismissedBy = time.Time{}, "", time.Time{}, "", time.Time{}, ""
	}
	v.DismissalReason = ""
	if state == stateDismiss {
		_, rest, ok := strings.Cut(req.Query, "dismissalReason: ")
		if ok {
			v.DismissalReason = strings.FieldsFunc(rest, func(r rune) bool { return r == ' ' || r == '}' || r == ',' })[0]
		}
	}
	v.State, v.UpdatedAt = state, now
	v.StateComment = ""
	if req.Variables.Comment != nil {
		v.StateComment = *req.Variables.Comment
	}
}

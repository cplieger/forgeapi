// Package spec is forgeapi's expectation table: what each operation does on each
// product, held once, each entry stating what a forge was measured or documented
// to do.
//
// Three consumers read it and nothing else states these facts. The generator
// under internal/gen renders the per-forge block of every Client method's godoc
// and the support matrix in SUPPORT.md; gen_test.go fails when either would
// change; and the conformance suite iterates one case per entry.
//
//nolint:goconst // each entry spells its method and route literally, so a row reads whole without a constant to look up
package spec

import (
	"iter"
	"slices"
	"time"
)

// Product is one of the four forge products, spelled as every rendering spells it.
type Product string

// The four products. Products fixes the column order: GitHub first because it is
// the measured column, then GitLab, then the two the Gitea family serves.
const (
	GitHub  Product = "GitHub"
	GitLab  Product = "GitLab"
	Gitea   Product = "Gitea"
	Forgejo Product = "Forgejo"
)

// Products is the column order of every generated rendering.
var Products = [...]Product{GitHub, GitLab, Gitea, Forgejo}

// Support is how much of an operation a product serves.
type Support string

// The support statuses a matrix cell can carry. Unsupported says the PRODUCT
// carries no such operation, so detection refuses the call on every instance.
// No partly-supported status exists: a departure is per field, in the
// generated godoc beside the field it qualifies.
const (
	Supported   Support = "supported"
	Unsupported Support = "unsupported"
)

// Kind is why a product's field departs from the normalized contract.
type Kind string

// The four departure kinds. The first three are a field the product cannot
// supply, one that arrives in another structure, and one that arrives in another
// form. The fourth is a cell no measurement lane could read, which is a
// departure from a CONFIRMED contract rather than from the contract itself.
const (
	CannotSupply      Kind = "cannot supply"
	DiffersInShape    Kind = "differs in shape"
	DiffersInSpelling Kind = "differs in spelling"
	NotMeasured       Kind = "not measured"
)

// Requests is one call's price in requests the instance bills: every request sent,
// failed attempts included, less a not-modified answer a product prices at zero in
// Revalidations. Min and Max are equal for one figure and differ for a range, whose
// arms are a degradation path or a fold's pages rather than an estimate.
type Requests struct {
	// Named is what a name PerName counts is, "label name": set wherever
	// PerName or PerNameCeiling is.
	Named string
	Min   int
	Max   int
	// PerItem counts the further requests each row costs: the Gitea family's
	// folded status, one read per row.
	PerItem int
	// PerItemCeiling counts the further requests a row may cost beyond PerItem:
	// GitLab's fork lookup on its cross-repository list, one per distinct fork.
	PerItemCeiling int
	// PerName counts the further requests each name the call names costs:
	// one removal per label name where the product removes one label per
	// request, one read per permission a probe names, or a re-read per 100
	// organizations an owner walk's page reads again. Named is the noun.
	PerName int
	// PerNameCeiling counts the further requests a name may cost beyond PerName:
	// a removal sent only for a name the item carries.
	PerNameCeiling int
	// Paged says the figure is per page of a continued list, capped by
	// Budget.ListPages.
	Paged bool
}

// Departure is one field a product does not deliver as the contract states.
//
// Says is the measurement's own words about that cell, kept verbatim so the
// generated documentation states what was read rather than a paraphrase.
type Departure struct {
	Field string
	Kind  Kind
	Says  string
}

// Where is the part of one request a [Sent] names.
type Where string

// inQuery is the one part of a request a decision rides in this table, its
// query. The part is per product rather than per operation, since a product
// can state the same decision in another part of its request.
const inQuery Where = "query"

// Holds is what decides the value one [Sent] names, which is what lets the table
// state a request fact without holding a fixture's own values: a literal is
// spelled here, and everything else is the value the CALLER supplied, resolved by
// whoever drives the call.
type Holds string

// What a sent field can hold. HoldsNothing is the absence of the field itself,
// which is a decision as much as a value is: a request that omits a flag gets the
// product's default for it, and a default that arms something is the defect this
// column exists to catch.
const (
	HoldsLiteral Holds = "literal"
	HoldsNothing Holds = "nothing"
)

// Sent is one fact about what a call PUTS ON THE WIRE: a request field a consumer
// relies on, where a wrong default would change the request silently.
//
// Field is the product's own wire spelling. Value is the JSON the field carries,
// read only where Holds is HoldsLiteral; a literal rides every request of the
// call whose row's Query takes Field. Says states the decision the field
// carries, which the generated documentation publishes.
type Sent struct {
	Field string
	Where Where
	Holds Holds
	Value string
	Says  string
}

// Entry is one operation on one product. Each field documents itself.
type Entry struct {
	Method string
	// Package is the module-relative path of the extension package that
	// owns the operation, empty for the root's.
	Package string
	Product Product
	// Exercises names the endpoint or document the call reaches; it is empty
	// on an Unsupported entry, whose product carries no such verb.
	Exercises string
	// Needs is the capability detection can refuse the call on, empty where
	// none gates it.
	Needs   string
	Support Support
	// Departures holds only the fields that depart from the contract, so the
	// generated blocks stay short.
	Departures []Departure
	// Sends holds the request facts a consumer relies on, empty where the
	// request carries no decision or no family implements the column.
	Sends []Sent
	// Variants is each alternative first exchange the call can start on,
	// empty where the call sends nothing on this product.
	Variants []Variant
	// Rows is every exchange the call sends on this product.
	Rows     []Row
	Requests Requests
	// Preflights is how many preflight exchanges one call sends, the
	// allowance each of their attempts spends one of.
	Preflights int
}

// Op is the operation's name: a root method's without its receiver, an
// extension's whole, "owners.ReadByID", so two packages' names never meet.
func (e *Entry) Op() string {
	if e.Package != "" {
		return e.Method
	}
	for i := range len(e.Method) {
		if e.Method[i] == '.' {
			return e.Method[i+1:]
		}
	}
	return e.Method
}

// Row is the entry's row named name.
func (e *Entry) Row(name string) (Row, bool) {
	for i := range e.Rows {
		if e.Rows[i].Name == name {
			return e.Rows[i], true
		}
	}
	return Row{}, false
}

// Variant is one alternative of an operation's first exchange. Name is the
// operation's own name where it has one variant, and "<op>:<alternative>"
// where its inputs choose between first rows; Selects says which inputs choose
// it, empty on a sole variant. An extension operation's variant carries its
// package's name, "owners.ReadByID". Row names the entry's row it starts on.
type Variant struct {
	Name    string
	Selects string
	Row     string
}

// Exchange is what one row's exchange does on the instance.
type Exchange string

// The four exchange kinds: a read, a read a write operation relies on, a
// write, and a credential source's own mint.
const (
	ExchangeRead      Exchange = "read"
	ExchangePreflight Exchange = "preflight"
	ExchangeWrite     Exchange = "write"
	ExchangeMint      Exchange = "mint"
)

// Replay is a row's resend policy after a definitive 401: no resend, a
// read's two, or a write's one where the forge cannot have acted.
type Replay string

// The three replay policies.
const (
	ReplayNone Replay = "none"
	ReplayRead Replay = "read"
	ReplayOnce Replay = "once"
)

// Row is one physical exchange an operation sends on a product. Name is
// "METHOD /route" under the API root, a placeholder in braces, or a
// document's name where Document is set.
type Row struct {
	Name     string
	Exchange Exchange
	Replay   Replay
	// Credential is whether an anonymous connection may send the exchange.
	// A variant is served anonymously where its first row is optional, so
	// an entry with such a variant holds every row no variant starts on
	// optional too.
	Credential Credential
	// Pool is a pool constant of the product, which the row's every attempt
	// is charged to until an answer refines it.
	Pool string
	// Redirect is whether the exchange follows a redirect inside its
	// boundary: none on every write and on the identity, witness and grant
	// reads, whose answer must come from the approved endpoint itself.
	Redirect Redirect
	// Spans is, on a GitHub REST list row, whether one page can reach
	// several owners. Such a page is sent unconditional on a token that is
	// not an App's: GitHub leaves out an organisation SAML SSO withholds
	// and its ETag covers the body alone, so a 304 cannot say whether that
	// authorization changed.
	Spans Spans
	// Floor is the lowest version of a self-managed instance that serves
	// the row, empty where every version does; a known instance runs its
	// forge's newest release and holds none.
	Floor string
	// Query is every query key the route takes; a redirect hop carrying
	// another is refused.
	Query []string
	// Needs is, on a version row, what a credential must carry to read the
	// version, one entry per credential form, any one of which reads it:
	// the requirement a refused read answers where the refusal named none.
	// On an extension row it is what the row's own role or scope refusal
	// of an answer names, where the forge's answer names nothing.
	Needs []string
	// Dropped is each member name of the row's answer, at any depth, that
	// carries a credential the forge sends and no decoder of the row may
	// name: the transport refuses, before sending, an answer type that can.
	// A name starting "/" is a member of the answer's top-level object
	// alone, so a member below it may decode into a map.
	Dropped []string
	// Text is an extension document row's GraphQL document, which the seam
	// sends and an extension never writes; a base document's text is its
	// family wire package's.
	Text string
	// Scope is which repository a document row's answer names: none for a
	// mutation, which addresses its node by id, else one or a list's.
	Scope Scope
	// Repeat is a document row's repeated alias block, nil for none.
	Repeat *Repeat
	// Slots is each literal argument a GitLab document row's text holds,
	// which the seam writes from the call's values.
	Slots []Slot
	// Absent is each path of a document row whose NOT_FOUND, with null
	// data there, is the answer for no such node; "{i}" stands for a
	// repeated alias's index.
	Absent []string
	// Estimate is the primary units one exchange spends in Pool, reserved
	// whole before it is sent: 1 for a request, and for a GitHub document the
	// points GitHub's prediction rule gives its text.
	Estimate int
	// Points is the secondary-point price GitHub publishes for the exchange's
	// kind of request, 1 for a read and 5 for a write, and 0 on a product
	// that publishes none.
	Points int
	// PageMax is, on a GitHub REST list row whose route serves fewer rows a
	// page than the family's 100, the most one page serves whatever per_page
	// asks: a page holding that many is full. 0 is the family's own.
	PageMax int
	// WholeGrant says the row's answer is read as the installation's whole
	// grant, so the transport sends it only on a token whose source reports
	// that grant: an installation's inventory, where a token narrowed to
	// named repositories would read every other repository as gone. Such a
	// row needs the credential.
	WholeGrant bool
	// HostedOnly says only the product's hosted instance, github.com, serves
	// the row: a self-managed instance's description lists no such route, so
	// a client of one refuses it before any request.
	HostedOnly bool
	Document   bool
}

// Scope is which repository a document row's answer names, which the seam
// compares with the addressed one.
type Scope string

// The Scope members.
const (
	ScopeNone   Scope = ""
	ScopeList   Scope = "list"
	ScopeSingle Scope = "single"
)

// Repeat is a document's repeated alias block: Block, with "{i}" the
// alias's index, sent once per value under Parent at the text's "{repeat}"
// mark, each value bound as the Int! variable Var plus the index, which the
// text's "{repeat-vars}" mark declares; at most Max.
type Repeat struct {
	Parent string
	Block  string
	Var    string
	Max    int
}

// Slot is a literal argument at a document row's "{Name}" mark: the seam
// writes "Arg: " and the call's values, an enum member each, a list where
// List is set, or one global id of the GlobalID prefix and a positive
// number, quoted; Default where the call names none, nothing where that is
// empty too. A GitLab document writes every enum and id as a literal,
// since a variable of an Enterprise Edition type fails Community Edition's
// validation (variableRequiresValidType).
type Slot struct {
	Name     string
	Arg      string
	GlobalID string
	Members  []string
	Default  []string
	List     bool
}

// Spans is a GitHub REST list row's owner reach.
type Spans string

// The two owner reaches: one page can answer several owners' rows, or one
// owner's alone.
const (
	SpansOwners Spans = "owners"
	SpansOne    Spans = "one"
)

// Credential is a row's credential policy.
type Credential string

// The three credential policies: the exchange needs the connection's
// credential, is served on an anonymous connection too, or never carries the
// connection's credential, which asks the source nothing.
const (
	CredentialRequired Credential = "required"
	CredentialOptional Credential = "optional"
	CredentialNever    Credential = "never"
)

// Redirect is a row's redirect policy.
type Redirect string

// The two redirect policies.
const (
	RedirectFollow Redirect = "follow"
	RedirectNone   Redirect = "none"
)

// resumesUnderAnyBound is the clause of a list that continues from the
// forge's own position or from an offset into an answer it read.
const resumesUnderAnyBound = "the continuation records no page bound, so a walk resumes under any"

// gitlabNextPage is the clause of a page-numbered GitLab list on how it
// reads its next page (docs/pagination.md).
const gitlabNextPage = "the next page while the answer names the page after it, in x-next-page or the link field's next relation, an answer naming another page, naming one twice, naming two pages in its two fields or stating neither a next page nor the end refused answer_mismatch"

// The pool names the table's variants spell, each a constant of its product.
const (
	PoolCore       = "core"
	poolGraphQL    = "graphql"
	PoolGitLabAPI  = "throttle_authenticated_api"
	PoolService    = "service"
	selectsNoOwner = "without WithOwner"
	selectsOwner   = "WithOwner naming a login with a character other than a digit"
	selectsDigits  = "WithOwner naming a login of digits alone"
	selectsLogin   = "a login with a character other than a digit"
	selectsNumeric = "a login of digits alone"
	selectsByRef   = "a ByRef selector"
	selectsByID    = "a ByForgeID selector"
)

// NeedSignIn is a version row's [Row.Needs] entry where the only requirement
// is a credential the instance accepts.
const NeedSignIn = "sign-in"

// GitLab's version requirement in each credential form: a legacy token's
// scope and a fine-grained token's instance permission.
const (
	NeedReadAPI      = "read_api"
	NeedMetadataRead = "Metadata: Read"
)

// VersionRead is the version operation every version-dependent read sends.
const VersionRead = "instanceVersion"

// Versions is the version rows beside [Table], one read per product. They are
// no method of the root, so the generator renders none of them.
var Versions = versionEntries()

// versionEntries is each product's version entry.
func versionEntries() []Entry {
	routes := []struct {
		product Product
		row     Row
	}{
		// GitLab gates /metadata on read_api for a legacy token and on the
		// instance permission "Metadata: Read" for a fine-grained one
		// (lib/api/api.rb, lib/api/metadata.rb).
		{GitLab, Row{Name: "GET /metadata", Pool: PoolGitLabAPI, Needs: []string{NeedReadAPI, NeedMetadataRead}}},
		{GitHub, Row{Name: "GET /meta", Pool: PoolCore, Points: 1, Needs: []string{NeedSignIn}}},
		{Gitea, Row{Name: "GET /version", Pool: PoolService, Needs: []string{NeedSignIn}}},
		{Forgejo, Row{Name: "GET /version", Pool: PoolService, Needs: []string{NeedSignIn}}},
	}
	out := make([]Entry, 0, len(routes))
	for i := range routes {
		r := &routes[i]
		row := r.row
		row.Exchange, row.Replay, row.Credential, row.Estimate, row.Redirect = ExchangeRead, ReplayRead, CredentialOptional, 1, RedirectNone
		out = append(out, Entry{
			Method: VersionRead, Product: r.product, Support: Supported,
			Variants: []Variant{{Name: VersionRead, Row: row.Name}}, Rows: []Row{row},
			Requests: Requests{Max: 1},
		})
	}
	return out
}

// VersionNeeds is product p's version requirement, its [Row.Needs].
func VersionNeeds(p Product) []string {
	_, row, _ := Start(p, VersionRead)
	return slices.Clone(row.Needs)
}

// VersionAtLeast reports whether the dotted version v is floor or later,
// comparing each member's leading digits in order, so "17.11.0-ee" is
// 17.11.0.
func VersionAtLeast(v, floor string) bool {
	have, want := members(v), members(floor)
	for i, w := range want {
		h := 0
		if i < len(have) {
			h = have[i]
		}
		if h != w {
			return h > w
		}
	}
	return true
}

// members is each dot-separated member's leading digits as a number.
func members(v string) []int {
	out := []int{0}
	digits := true
	for _, r := range v {
		switch {
		case r == '.':
			out, digits = append(out, 0), true
		case digits && r >= '0' && r <= '9' && out[len(out)-1] <= 1<<20:
			out[len(out)-1] = out[len(out)-1]*10 + int(r-'0')
		default:
			digits = false
		}
	}
	return out
}

// entries is every entry the drivers send: [Table]'s, then [Versions]'.
func entries() iter.Seq[*Entry] {
	return func(yield func(*Entry) bool) {
		for _, t := range [][]Entry{Table, Versions} {
			for i := range t {
				if !yield(&t[i]) {
					return
				}
			}
		}
	}
}

// Start is the entry of variant v for product p and the row it starts on,
// and false where v is no variant of an operation p sends.
func Start(p Product, v string) (*Entry, Row, bool) {
	for e := range entries() {
		if e.Product != p {
			continue
		}
		for _, variant := range e.Variants {
			if variant.Name == v {
				row, ok := e.Row(variant.Row)
				return e, row, ok
			}
		}
	}
	return nil, Row{}, false
}

// Physical is the row named name that operation op sends on product p, and
// false where op declares none by that name there. Two families' extension
// packages of one name spell an operation alike, and only one serves p.
func Physical(p Product, op, name string) (Row, bool) {
	for e := range entries() {
		if e.Product == p && e.Op() == op && e.Support == Supported {
			return e.Row(name)
		}
	}
	return Row{}, false
}

// Fields counts the output fields each operation publishes, which is one row of
// its measured table and the same count on all four products. A rendering reads
// it to tell a column that departs on every field from one that departs on most.
var Fields = map[string]int{
	"Client.Whoami":          6,
	"Client.ResolveOwner":    4,
	"Client.ListOwners":      4,
	"Client.ReadRepo":        19,
	"Client.ListRepos":       17,
	"Open":                   4,
	"Client.GrantCaps":       2,
	"Client.RepoAffordances": 6,
	"Client.BudgetState":     5,
	"Client.ListIssues":      28,
	"Client.ReadIssue":       24,
	"Client.ListMyIssues":    29,
	"Client.ListRuns":        23,
	"Client.ReadRun":         19,
}

// Table is the expectation table: one entry per operation per product, in the
// operation order client.go declares and the product order every rendering uses.
var Table = withRepoFields(slices.Concat([]Entry{
	{
		Method:   "Client.Whoami",
		Product:  GitHub,
		Variants: []Variant{{Name: "Whoami", Row: "GET /user"}},
		Rows: []Row{
			{Name: "GET /user", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone},
			{Name: "GET /app", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone},
			{Name: "GET /versions", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone},
		},
		Exercises: "GET /user, whose X-OAuth-Scopes header carries the scopes, and the token's kind from its documented prefix with no request, or GET /app under an App's own JWT, whose account is the App and whose token kind is TokenUnknown; on the connection's first REST request, GET /versions first, which decides the API version pin",
		Requests:  Requests{Min: 1, Max: 2},
		Support:   Supported,
	},
	{
		Method:   "Client.Whoami",
		Product:  GitLab,
		Variants: []Variant{{Name: "Whoami", Row: "GET /user"}},
		Rows: []Row{
			{Name: "GET /user", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolGitLabAPI, Estimate: 1, Redirect: RedirectNone},
			{Name: "GET /personal_access_tokens/self", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolGitLabAPI, Estimate: 1, Redirect: RedirectNone},
		},
		Exercises: "GET /api/v4/user, and for a token carrying the glpat- prefix GET /api/v4/personal_access_tokens/self once per client, whose granular flag tells a fine-grained token",
		Requests:  Requests{Min: 1, Max: 2},
		Support:   Supported,
		Departures: []Departure{
			{
				Field: "Scopes",
				Kind:  CannotSupply,
				Says:  "nil: the user route carries no scope list among its 41 keys, and the token route's scopes describe one token rather than the grant",
			},
			{
				Field: "error, scope insufficient",
				Kind:  NotMeasured,
				Says:  "unmeasured, needs a GitLab token holding no user read: the fine-grained token measured holds User: Read and the user route answered it 200",
			},
		},
	},
	{
		Method:    "Client.Whoami",
		Product:   Gitea,
		Variants:  []Variant{{Name: "Whoami", Row: "GET /user"}},
		Rows:      []Row{{Name: "GET /user", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolService, Estimate: 1, Redirect: RedirectNone}},
		Exercises: "GET /api/v1/user",
		Requests:  Requests{Min: 1, Max: 1},
		Support:   Supported,
		Departures: []Departure{
			{
				Field: "Scopes",
				Kind:  CannotSupply,
				Says:  "nil: the user route carries no scope list and its response no scope header",
			},
		},
	},
	{
		Method:    "Client.Whoami",
		Product:   Forgejo,
		Variants:  []Variant{{Name: "Whoami", Row: "GET /user"}},
		Rows:      []Row{{Name: "GET /user", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolService, Estimate: 1, Redirect: RedirectNone}},
		Exercises: "GET /api/v1/user",
		Requests:  Requests{Min: 1, Max: 1},
		Support:   Supported,
		Departures: []Departure{
			{
				Field: "Scopes",
				Kind:  CannotSupply,
				Says:  "nil: the user route carries no scope list and its response no scope header",
			},
		},
	},
	{
		Method:  "Client.ResolveOwner",
		Product: GitHub,
		Variants: []Variant{
			{Name: "ResolveOwner:login", Selects: selectsLogin, Row: "GET /users/{owner}"},
			{Name: "ResolveOwner:digits", Selects: selectsNumeric, Row: "GET /users/{owner}"},
		},
		Rows: []Row{
			{Name: "GET /users/{owner}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectFollow},
			{Name: "GET /versions", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone},
		},
		Exercises: "GET /users/{owner}, whose type names a user or an organization alike; on the connection's first REST request, GET /versions first, which decides the API version pin",
		Requests:  Requests{Min: 0, Max: 2},
		Support:   Supported,
	},
	{
		Method:  "Client.ResolveOwner",
		Product: GitLab,
		Variants: []Variant{
			{Name: "ResolveOwner:login", Selects: selectsLogin, Row: "GET /namespaces/{owner}"},
			{Name: "ResolveOwner:digits", Selects: selectsNumeric, Row: "OwnerLookup"},
		},
		Rows: []Row{
			{Name: "GET /namespaces/{owner}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolGitLabAPI, Estimate: 1, Redirect: RedirectFollow},
			{Name: "OwnerLookup", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolGitLabAPI, Document: true, Estimate: 1, Redirect: RedirectFollow},
		},
		Exercises: "GET /api/v4/namespaces/{owner}, whose kind names a user or a group; a login of digits alone, which that route reads as a numeric id, by name through the OwnerLookup document instead, the group or the user whose path is the login",
		Requests:  Requests{Min: 1, Max: 1},
		Support:   Supported,
	},
	{
		Method:  "Client.ResolveOwner",
		Product: Gitea,
		Variants: []Variant{
			{Name: "ResolveOwner:login", Selects: selectsLogin, Row: "GET /orgs/{owner}"},
			{Name: "ResolveOwner:digits", Selects: selectsNumeric, Row: "GET /orgs/{owner}"},
		},
		Rows: []Row{
			{Name: "GET /orgs/{owner}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow},
			{Name: "GET /users/{owner}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow},
		},
		Exercises: "GET /api/v1/orgs/{owner}, then GET /api/v1/users/{owner} where that answers 404; from 28, GET /api/v1/users/{owner} alone, whose type names a user or an organization",
		Requests:  Requests{Min: 1, Max: 2},
		Support:   Supported,
	},
	{
		Method:  "Client.ResolveOwner",
		Product: Forgejo,
		Variants: []Variant{
			{Name: "ResolveOwner:login", Selects: selectsLogin, Row: "GET /orgs/{owner}"},
			{Name: "ResolveOwner:digits", Selects: selectsNumeric, Row: "GET /orgs/{owner}"},
		},
		Rows: []Row{
			{Name: "GET /orgs/{owner}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow},
			{Name: "GET /users/{owner}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow},
		},
		Exercises: "GET /api/v1/orgs/{owner}, then GET /api/v1/users/{owner} where that answers 404, since the user record carries no type",
		Requests:  Requests{Min: 1, Max: 2},
		Support:   Supported,
	},
	{
		Method:   "Client.ListOwners",
		Product:  GitHub,
		Variants: []Variant{{Name: "ListOwners", Row: "GET /user"}},
		Rows: []Row{
			{Name: "GET /user", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectFollow},
			{Name: "GET /user/orgs", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectFollow, Query: []string{"page", "per_page"}, Spans: SpansOwners},
			{Name: "GET /user/installations", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectFollow, Query: []string{"page", "per_page"}, Spans: SpansOwners},
			{Name: "GET /versions", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone},
		},
		Exercises: "GET /user for the own namespace on the first page alone, then by the token's kind: a fine-grained token, which GET /user/orgs answers an empty list, its own namespace alone; an App user token GET /user/orgs, then GET /user/installations, each of whose pages reads GET /user/orgs again to its end to drop the owners already answered; any other token GET /user/orgs; under a positive page budget, a continuation of an App user token's walk resumed on another kind of token, or of another kind's walk resumed on an App user token, refused cursor_invalid, as is any continuation on a fine-grained token, whose list is one page; on an App user token, an installations page whose reread of GET /user/orgs chains other organization ids than the walk's first list, or the same ids in another order, refused list_changed; on the connection's first REST request, GET /versions first, which decides the API version pin",
		Requests:  Requests{Min: 0, Max: 3, Paged: true, PerNameCeiling: 1, Named: "100 organizations"},
		Support:   Supported,
	},
	{
		Method:   "Client.ListOwners",
		Product:  GitLab,
		Variants: []Variant{{Name: "ListOwners", Row: "CurrentNamespace"}},
		Rows: []Row{
			{Name: "CurrentNamespace", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolGitLabAPI, Document: true, Estimate: 1, Redirect: RedirectFollow},
			{Name: "GET /groups", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolGitLabAPI, Estimate: 1, Redirect: RedirectFollow, Query: []string{"page", "per_page", "all_available"}},
		},
		Exercises: "the CurrentNamespace document for the own namespace on the first page alone, then GET /api/v4/groups with all_available=false, the groups the account belongs to at any level and their descendants and ancestors, never a public group it does not belong to",
		Requests:  Requests{Min: 1, Max: 2, Paged: true},
		Support:   Supported,
		Sends: []Sent{
			{Field: "all_available", Where: inQuery, Holds: HoldsLiteral, Value: "false", Says: "the groups the account belongs to, never every group an administrator can read"},
			{Field: "min_access_level", Where: inQuery, Holds: HoldsNothing, Says: "no access floor, which would drop a Minimal Access membership and every group reached through a project or a subgroup"},
		},
	},
	{
		Method:   "Client.ListOwners",
		Product:  Gitea,
		Variants: []Variant{{Name: "ListOwners", Row: "GET /user"}},
		Rows: []Row{
			{Name: "GET /user", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow},
			{Name: "GET /user/orgs", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow, Query: []string{"page", "limit"}},
			{Name: "GET /settings/api", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow},
		},
		Exercises: "GET /api/v1/user for the own namespace on the first page alone, then GET /api/v1/user/orgs; before the first list page, GET /api/v1/settings/api where the client read no max_response_items within the last minute, which Open's walk reads and a pinned connection does not",
		Requests:  Requests{Min: 1, Max: 3, Paged: true},
		Support:   Supported,
	},
	{
		Method:   "Client.ListOwners",
		Product:  Forgejo,
		Variants: []Variant{{Name: "ListOwners", Row: "GET /user"}},
		Rows: []Row{
			{Name: "GET /user", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow},
			{Name: "GET /user/orgs", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow, Query: []string{"page", "limit"}},
			{Name: "GET /settings/api", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow},
		},
		Exercises: "GET /api/v1/user for the own namespace on the first page alone, then GET /api/v1/user/orgs; before the first list page, GET /api/v1/settings/api where the client read no max_response_items within the last minute, which Open's walk reads and a pinned connection does not",
		Requests:  Requests{Min: 1, Max: 3, Paged: true},
		Support:   Supported,
	},
	{
		Method:  "Client.ReadRepo",
		Product: GitHub,
		Variants: []Variant{
			{Name: "ReadRepo:path", Selects: selectsByRef, Row: "GET /repos/{owner}/{repo}"},
			{Name: "ReadRepo:id", Selects: selectsByID, Row: "GET /repositories/{id}"},
		},
		Rows: []Row{
			{Name: "GET /repos/{owner}/{repo}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectFollow, Dropped: droppedRepo},
			{Name: "GET /repositories/{id}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectFollow, Dropped: droppedRepo},
			{Name: "GET /versions", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone},
		},
		Exercises: "GET /repos/{owner}/{repo}, whose owner.type names the owner's kind, and where the repository moved, the 301 to /repositories/{id} it answers, followed to the new home; by forge id GET /repositories/{id}; on the connection's first REST request, GET /versions first, which decides the API version pin",
		Requests:  Requests{Min: 0, Max: 3},
		Support:   Supported,
	},
	{
		Method:  "Client.ReadRepo",
		Product: GitLab,
		Variants: []Variant{
			{Name: "ReadRepo:path", Selects: selectsByRef, Row: "GET /projects/{id}"},
			{Name: "ReadRepo:id", Selects: selectsByID, Row: "GET /projects/{id}"},
		},
		Rows: []Row{
			{Name: "GET /projects/{id}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolGitLabAPI, Estimate: 1, Redirect: RedirectFollow, Dropped: []string{"runners_token"}},
			{Name: "GET /personal_access_tokens/self", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolGitLabAPI, Estimate: 1, Redirect: RedirectNone},
		},
		Exercises: "GET /api/v4/projects/{id} by path or by forge id, whose namespace.kind names the owner's kind, and where the project moved, the 301 to /projects/{id} it answers, followed to the new home; where a project's role allows a push, GET /api/v4/personal_access_tokens/self once per client, whose scopes say whether the token may push",
		Requests:  Requests{Min: 1, Max: 3},
		Support:   Supported,
		Departures: []Departure{
			gitlabProjectSpelling,
			{Field: "Affordances.Support(CapHasIssues)", Kind: DiffersInShape, Says: "varies by permission"},
			{Field: "Affordances.Support(CapCanPush)", Kind: DiffersInShape, Says: "from a role integer, held to the token's scopes"},
			{Field: "Affordances.Support(CapHasIssues).Evidence", Kind: CannotSupply, Says: "no source on the row, anonymous"},
		},
	},
	{
		Method:  "Client.ReadRepo",
		Product: Gitea,
		Variants: []Variant{
			{Name: "ReadRepo:path", Selects: selectsByRef, Row: "GET /repos/{owner}/{repo}"},
			{Name: "ReadRepo:id", Selects: selectsByID, Row: "GET /repositories/{id}"},
		},
		Rows: []Row{
			{Name: "GET /repos/{owner}/{repo}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow},
			{Name: "GET /repositories/{id}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow},
			{Name: "GET /orgs/{owner}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow},
			{Name: "GET /users/{owner}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow},
		},
		Exercises: "GET /api/v1/repos/{owner}/{repo}, and where the repository moved, the 301 it answers, followed to the new home; by forge id GET /api/v1/repositories/{id}, which authenticates; from 28 the record's owner.type names the owner's kind, before 28 GET /api/v1/orgs/{owner}, then GET /api/v1/users/{owner} where that answers 404",
		Requests:  Requests{Min: 1, Max: 4},
		Support:   Supported,
	},
	{
		Method:  "Client.ReadRepo",
		Product: Forgejo,
		Variants: []Variant{
			{Name: "ReadRepo:path", Selects: selectsByRef, Row: "GET /repos/{owner}/{repo}"},
			{Name: "ReadRepo:id", Selects: selectsByID, Row: "GET /repositories/{id}"},
		},
		Rows: []Row{
			{Name: "GET /repos/{owner}/{repo}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow},
			{Name: "GET /repositories/{id}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow},
			{Name: "GET /orgs/{owner}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow},
			{Name: "GET /users/{owner}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow},
		},
		Exercises: "GET /api/v1/repos/{owner}/{repo}, and where the repository moved, the 301 it answers, followed to the new home; by forge id GET /api/v1/repositories/{id}, which authenticates; the record's owner states no kind, so GET /api/v1/orgs/{owner}, then GET /api/v1/users/{owner} where that answers 404",
		Requests:  Requests{Min: 1, Max: 4},
		Support:   Supported,
	},
	{
		Method:  "Client.ListRepos",
		Product: GitHub,
		Variants: []Variant{
			{Name: "ListRepos:credential", Selects: selectsNoOwner, Row: "GET /user/repos"},
			{Name: "ListRepos:owner", Selects: selectsOwner, Row: "RepoOwned"},
			{Name: "ListRepos:digitowner", Selects: selectsDigits, Row: "RepoOwned"},
		},
		Rows: []Row{
			{Name: "GET /user/repos", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectFollow, Query: []string{"page", "per_page", "visibility"}, Spans: SpansOwners, Dropped: droppedRepo},
			{Name: "RepoOwned", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: poolGraphQL, Document: true, Estimate: 2, Points: 1, Redirect: RedirectFollow},
			{Name: "GET /versions", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone},
		},
		Exercises: "GET /user/repos, under WithVisibility with visibility=public, or private for the private and internal filters, the route's private counting an internal repository, the rows of the other dropped after reading, so a page can hold fewer rows than its bound; under an owner scope the RepoOwned document, repositoryOwner(login: {owner}) with ownerAffiliations [OWNER], which resolves a user and an organization alike, its repositoryTopics at their most of 20, under WithVisibility with privacy PUBLIC, or PRIVATE for the private and internal filters, the rows of the other dropped the same way, and under an owner scope " + resumesUnderAnyBound + "; on the connection's first REST request, GET /versions first, which decides the API version pin",
		Requests:  Requests{Min: 0, Max: 2, Paged: true},
		Support:   Supported,
		Sends: []Sent{
			{Field: "visibility", Where: inQuery, Holds: HoldsNothing, Says: "every visibility the credential reaches, unless WithVisibility names one"},
		},
		Departures: []Departure{
			{
				Field: "Items[].Affordances.MergeStrategies",
				Kind:  CannotSupply,
				Says:  "empty: absent on a listing row without an owner scope",
			},
			{
				Field: "Items[].CloneURL, under an owner scope",
				Kind:  DiffersInShape,
				Says:  "the document has no HTTPS clone field, so it is the repository url with .git appended",
			},
			{
				Field: "Total",
				Kind:  CannotSupply,
				Says:  "nil: neither the listing route nor the owner document states a total",
			},
		},
	},
	{
		Method:  "Client.ListRepos",
		Product: GitLab,
		Variants: []Variant{
			{Name: "ListRepos:credential", Selects: selectsNoOwner, Row: "GET /projects"},
			{Name: "ListRepos:owner", Selects: selectsOwner, Row: "GET /groups/{owner}/projects"},
			{Name: "ListRepos:digitowner", Selects: selectsDigits, Row: "OwnerLookup"},
		},
		Rows: []Row{
			{Name: "GET /projects", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolGitLabAPI, Estimate: 1, Redirect: RedirectFollow, Query: []string{"page", "per_page", "membership", "visibility"}, Dropped: []string{"runners_token"}},
			{Name: "GET /groups/{owner}/projects", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolGitLabAPI, Estimate: 1, Redirect: RedirectFollow, Query: []string{"page", "per_page", "include_subgroups", "with_shared", "visibility"}, Dropped: []string{"runners_token"}},
			{Name: "GET /users/{owner}/projects", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolGitLabAPI, Estimate: 1, Redirect: RedirectFollow, Query: []string{"page", "per_page", "visibility"}, Dropped: []string{"runners_token"}},
			{Name: "OwnerLookup", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolGitLabAPI, Document: true, Estimate: 1, Redirect: RedirectFollow},
			{Name: "GET /personal_access_tokens/self", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolGitLabAPI, Estimate: 1, Redirect: RedirectNone},
		},
		Exercises: "GET /api/v4/projects; under an owner scope GET /api/v4/groups/{owner}/projects with include_subgroups=true and with_shared=false, and where that answers 404 for a one-segment owner, GET /api/v4/users/{owner}/projects, the user's personal namespace, on the first page alone, since the continuation names the route; an owner named by digits alone, which every namespace route reads as a numeric id, is first resolved by name through the OwnerLookup document to the id the route takes, one request more on every page, the group or the user it names read with no fallback, and a resumed walk of the group route whose lookup now finds no group, or of the user route whose lookup now finds no user, refused owner_unresolved; under WithVisibility each route with visibility=private, public or internal, GitLab's three levels; an empty first page of the user route that states the list ends is marked profile_hidden, GitLab's answer for a private profile too, except under WithVisibility where GET /api/v4/users/{owner}/projects with per_page=1 and no filter, one request more, answers a project or states more follow, so the user owns none at that level; X-Total states the page's Total; where a project's role allows a push, GET /api/v4/personal_access_tokens/self once per client, whose scopes say whether the token may push",
		Requests:  Requests{Min: 1, Max: 4, Paged: true},
		Support:   Supported,
		Sends: []Sent{
			{Field: "membership", Where: inQuery, Holds: HoldsLiteral, Value: "true", Says: "the projects the account is a member of, never every project the instance makes visible"},
			{Field: "visibility", Where: inQuery, Holds: HoldsNothing, Says: "every visibility, unless WithVisibility names one"},
		},
		Departures: []Departure{
			{
				Field: "Items[].Ref",
				Kind:  DiffersInSpelling,
				Says:  "namespace path selector",
			},
			{
				Field: "Items[].Affordances.Support(CapHasIssues)",
				Kind:  DiffersInShape,
				Says:  "varies by permission",
			},
			{
				Field: "Items[].Affordances.Support(CapCanPush)",
				Kind:  DiffersInShape,
				Says:  "from a role integer, held to the token's scopes",
			},
			{
				Field: "Items[].Affordances.Support(CapCanPush), under a group owner scope",
				Kind:  CannotSupply,
				Says:  "SupportUnknown: the group route answers its rows without the permissions object the other two routes carry",
			},
			{
				Field: "Items[].Affordances.Support(CapHasIssues).Evidence",
				Kind:  CannotSupply,
				Says:  "no source on the row, anonymous",
			},
			{
				Field: "error, owner unresolved",
				Kind:  CannotSupply,
				Says:  "no refusal for a user whose profile is private: the user route answers it an empty list, which the page marks profile_hidden, since it is no proof of a user owning nothing",
			},
		},
	},
	{
		Method:  "Client.ListRepos",
		Product: Gitea,
		Variants: []Variant{
			{Name: "ListRepos:credential", Selects: selectsNoOwner, Row: "GET /user/repos"},
			{Name: "ListRepos:owner", Selects: selectsOwner, Row: "GET /users/{owner}/repos"},
			{Name: "ListRepos:digitowner", Selects: selectsDigits, Row: "GET /users/{owner}/repos"},
		},
		Rows: []Row{
			{Name: "GET /user/repos", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow, Query: []string{"page", "limit"}},
			{Name: "GET /users/{owner}/repos", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow, Query: []string{"page", "limit"}},
			{Name: "GET /settings/api", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow},
			{Name: "GET /orgs/{owner}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow},
			{Name: "GET /users/{owner}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow},
		},
		Exercises: "GET /api/v1/user/repos; under an owner scope GET /api/v1/users/{owner}/repos, which resolves a user and an organization alike and pages before it drops the rows the caller has no unit access to, so its walk continues while the pages read cover fewer rows than X-Total-Count; before the first page, GET /api/v1/settings/api where the client read no max_response_items within the last minute, which Open's walk reads and a pinned connection does not; on Gitea before 28, whose record's owner states no kind, GET /api/v1/orgs/{owner}, then GET /api/v1/users/{owner} where that answers 404, once per distinct owner on the page; from 28 the record's owner type; neither route filters by visibility, so WithVisibility drops rows after reading; X-Total-Count on GET /api/v1/user/repos states the page's Total but under WithVisibility",
		Requests:  Requests{Min: 1, Max: 2, PerNameCeiling: 2, Named: "distinct owner", Paged: true},
		Support:   Supported,
	},
	{
		Method:  "Client.ListRepos",
		Product: Forgejo,
		Variants: []Variant{
			{Name: "ListRepos:credential", Selects: selectsNoOwner, Row: "GET /user/repos"},
			{Name: "ListRepos:owner", Selects: selectsOwner, Row: "GET /users/{owner}/repos"},
			{Name: "ListRepos:digitowner", Selects: selectsDigits, Row: "GET /users/{owner}/repos"},
		},
		Rows: []Row{
			{Name: "GET /user/repos", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow, Query: []string{"page", "limit"}},
			{Name: "GET /users/{owner}/repos", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow, Query: []string{"page", "limit"}},
			{Name: "GET /settings/api", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow},
			{Name: "GET /orgs/{owner}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow},
			{Name: "GET /users/{owner}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow},
		},
		Exercises: "GET /api/v1/user/repos; under an owner scope GET /api/v1/users/{owner}/repos, which resolves a user and an organization alike and pages before it drops the rows the caller has no unit access to, so its walk continues while the pages read cover fewer rows than X-Total-Count; before the first page, GET /api/v1/settings/api where the client read no max_response_items within the last minute, which Open's walk reads and a pinned connection does not; the record's owner states no kind, so GET /api/v1/orgs/{owner}, then GET /api/v1/users/{owner} where that answers 404, once per distinct owner on the page; neither route filters by visibility, so WithVisibility drops rows after reading; X-Total-Count on GET /api/v1/user/repos states the page's Total but under WithVisibility",
		Requests:  Requests{Min: 1, Max: 2, PerName: 1, PerNameCeiling: 1, Named: "distinct owner", Paged: true},
		Support:   Supported,
	},
	{
		Method:   "Open",
		Product:  GitHub,
		Variants: []Variant{{Name: "Open", Row: "GET /meta"}},
		Rows: []Row{
			{Name: "GET /meta", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone},
			{Name: "GET /versions", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone},
		},
		Exercises: "GET /meta, whose X-GitHub-Request-Id header names the family on every answer including a refusal, then GET /versions, which settles whether this instance serves the version this family pins, both held with the client",
		Requests:  Requests{Max: 2},
		Support:   Supported,
		Departures: []Departure{
			{
				Field: "Support(CapRerunChecks)",
				Kind:  CannotSupply,
				Says:  "no wire field: per repository",
			},
		},
	},
	{
		Method:    "Open",
		Product:   GitLab,
		Variants:  []Variant{{Name: "Open", Row: "GET /metadata"}},
		Rows:      []Row{{Name: "GET /metadata", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolGitLabAPI, Estimate: 1, Redirect: RedirectNone}},
		Exercises: "GET /api/v4/metadata, whose X-Gitlab-Meta header names the family on every answer including a refusal, held with the client",
		Requests:  Requests{Max: 1},
		Support:   Supported,
	},
	{
		Method:   "Open",
		Product:  Gitea,
		Variants: []Variant{{Name: "Open", Row: "GET /version"}},
		Rows: []Row{
			{Name: "GET /version", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolService, Estimate: 1, Redirect: RedirectNone},
			{Name: "GET /api/forgejo/v1/version", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolService, Estimate: 1, Redirect: RedirectNone},
			{Name: "GET /swagger.v1.json", Exchange: ExchangeRead, Replay: ReplayNone, Credential: CredentialNever, Pool: PoolService, Estimate: 1, Redirect: RedirectNone},
			{Name: "GET /settings/api", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolService, Estimate: 1, Redirect: RedirectNone},
		},
		Exercises: "neither X-Gitea-Version nor X-Forgejo-Version, which neither product sends, so GET /api/v1/version, whose body separates the two, then, for the product, GET /api/forgejo/v1/version, which Gitea answers 404, where the connection names the family, or GET /swagger.v1.json, whose title names it, where it does not; then GET /api/v1/settings/api, whose max_response_items every page-numbered list asks for at most, all held with the client",
		Requests:  Requests{Max: 3},
		Support:   Supported,
	},
	{
		Method:   "Open",
		Product:  Forgejo,
		Variants: []Variant{{Name: "Open", Row: "GET /version"}},
		Rows: []Row{
			{Name: "GET /version", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolService, Estimate: 1, Redirect: RedirectNone},
			{Name: "GET /api/forgejo/v1/version", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolService, Estimate: 1, Redirect: RedirectNone},
			{Name: "GET /swagger.v1.json", Exchange: ExchangeRead, Replay: ReplayNone, Credential: CredentialNever, Pool: PoolService, Estimate: 1, Redirect: RedirectNone},
			{Name: "GET /settings/api", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolService, Estimate: 1, Redirect: RedirectNone},
		},
		Exercises: "neither X-Gitea-Version nor X-Forgejo-Version, which neither product sends, so GET /api/v1/version, whose body's +gitea- mark separates the two, then GET /api/v1/settings/api, whose max_response_items every page-numbered list asks for at most, all held with the client; only where the body carries no mark, between them, GET /api/forgejo/v1/version, whose release names the product, where the connection names the family, or GET /swagger.v1.json, for the product its title names, and that route after the document's 404, where it does not",
		Requests:  Requests{Max: 4},
		Support:   Supported,
		Departures: []Departure{
			{
				Field: "Support(CapRerunChecks), before 17",
				Kind:  CannotSupply,
				Says:  "no: Forgejo serves no re-run verb before 17, which its version settles, so RerunScope is unknown",
			},
			{
				Field: "RerunScope(), from 17",
				Kind:  CannotSupply,
				Says:  "RerunScopeWholeRun: Forgejo serves the whole-run re-run and no failed-jobs route, which its version settles",
			},
		},
	},
	{
		Method:   "Client.GrantCaps",
		Product:  GitHub,
		Variants: []Variant{{Name: "GrantCaps", Row: "GET /user"}},
		Rows: []Row{
			{Name: "GET /user", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone},
			{Name: "GET /versions", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone},
			{Name: "GET /users/{owner}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone},
			{Name: "GET /orgs/{owner}/repos", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone, Query: []string{"type", "per_page"}, Dropped: droppedRepo},
			{Name: "GET /user/repos", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone, Query: []string{"visibility", "affiliation", "per_page"}, Spans: SpansOne, Dropped: droppedRepo},
			{Name: "GET /repos/{owner}/{repo}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone, Dropped: droppedRepo},
			{Name: "GET /repos/{owner}/{repo}/actions/artifacts", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone, Query: []string{"per_page"}},
			{Name: "GET /repos/{owner}/{repo}/actions/permissions", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone, Query: []string{"per_page"}},
			{Name: "GET /repos/{owner}/{repo}/actions/secrets", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone, Query: []string{"per_page"}},
			{Name: "GET /repos/{owner}/{repo}/branches", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone, Query: []string{"per_page"}},
			{Name: "GET /repos/{owner}/{repo}/code-scanning/alerts", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone, Query: []string{"per_page"}},
			{Name: "GET /repos/{owner}/{repo}/dependabot/alerts", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone, Query: []string{"per_page"}},
			{Name: "GET /repos/{owner}/{repo}/dependabot/secrets", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone, Query: []string{"per_page"}},
			{Name: "GET /repos/{owner}/{repo}/deployments", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone, Query: []string{"per_page"}},
			{Name: "GET /repos/{owner}/{repo}/hooks", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone, Query: []string{"per_page"}, Dropped: []string{memberSecret}},
			{Name: "GET /repos/{owner}/{repo}/issues", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone, Query: []string{"per_page"}, Dropped: droppedRepo},
			{Name: "GET /repos/{owner}/{repo}/pulls", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone, Query: []string{"per_page"}, Dropped: droppedRepo},
			{Name: "GET /repos/{owner}/{repo}/secret-scanning/alerts", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone, Query: []string{"per_page", "hide_secret"}, Dropped: []string{memberSecret}},
		},
		Exercises: "GET /user, whose X-OAuth-Scopes header carries the scope pair, once per client; on the connection's first REST request, GET /versions first, which decides the API version pin; WithProbe on a fine-grained token reads GET /users/{owner}, one page of the owner's private repositories, and one read route per probed permission against the first one",
		Requests:  Requests{Max: 4, PerName: 1, Named: "probed permission"},
		Support:   Supported,
		Sends: []Sent{
			{Field: "hide_secret", Where: inQuery, Holds: HoldsLiteral, Value: "true", Says: "the secret-scanning probe's alerts without the secret each one detected, which GitHub sends in clear by default"},
		},
	},
	{
		Method:    "Client.GrantCaps",
		Product:   GitLab,
		Variants:  []Variant{{Name: "GrantCaps", Row: "GET /personal_access_tokens/self"}},
		Rows:      []Row{{Name: "GET /personal_access_tokens/self", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolGitLabAPI, Estimate: 1, Redirect: RedirectNone}},
		Exercises: "nothing: the merge-state grant answers from the default, or from the scope refusal the connection last met; WithProbe reads GET /api/v4/personal_access_tokens/self once per client, whose scopes or granular permissions answer it",
		Requests:  Requests{Max: 1},
		Support:   Supported,
		Departures: []Departure{
			{
				Field: "Support(CapReadMergeState), after a scope refusal",
				Kind:  CannotSupply,
				Says:  "no token-permission source a request reads: the token route refused the fine-grained token for lacking [Personal Access Token: Read] at the user boundary, so once a refusal names what the credential lacks, the merge-state grant answers unknown with that refusal as its evidence",
			},
		},
	},
	{
		Method:    "Client.GrantCaps",
		Product:   Gitea,
		Exercises: "nothing: the merge state rides the pull-request record's mergeable flag, which every read of a pull request carries",
		Requests:  Requests{},
		Support:   Supported,
		Departures: []Departure{
			{
				Field: "Support(CapReadMergeState).Evidence",
				Kind:  CannotSupply,
				Says:  "no evidence object; body mergeable",
			},
		},
	},
	{
		Method:    "Client.GrantCaps",
		Product:   Forgejo,
		Exercises: "nothing: the merge state rides the pull-request record's mergeable flag, which every read of a pull request carries",
		Requests:  Requests{},
		Support:   Supported,
		Departures: []Departure{
			{
				Field: "Support(CapReadMergeState).Evidence",
				Kind:  CannotSupply,
				Says:  "no evidence object; body mergeable",
			},
		},
	},
	{
		Method:   "Client.RepoAffordances",
		Product:  GitHub,
		Variants: []Variant{{Name: "RepoAffordances", Row: "GET /repos/{owner}/{repo}"}},
		Rows: []Row{
			{Name: "GET /repos/{owner}/{repo}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectFollow, Dropped: droppedRepo},
			{Name: "GET /repositories/{id}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectFollow, Dropped: droppedRepo},
			{Name: "GET /versions", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone},
		},
		Exercises: "GET /repos/{owner}/{repo}, then one read against the id-addressed location to resolve the new home where it answered from another address; on the connection's first REST request, GET /versions first, which decides the API version pin",
		Requests:  Requests{Min: 0, Max: 4},
		Support:   Supported,
	},
	{
		Method:   "Client.RepoAffordances",
		Product:  GitLab,
		Variants: []Variant{{Name: "RepoAffordances", Row: "GET /projects/{id}"}},
		Rows: []Row{
			{Name: "GET /projects/{id}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolGitLabAPI, Estimate: 1, Redirect: RedirectFollow, Dropped: []string{"runners_token"}},
			{Name: "GET /personal_access_tokens/self", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolGitLabAPI, Estimate: 1, Redirect: RedirectNone},
		},
		Exercises: "GET /api/v4/projects/{id}, and where the project moved, the 301 to /projects/{id} it answers, followed to the new home the moved refusal names; where a project's role allows a push, GET /api/v4/personal_access_tokens/self once per client, whose scopes say whether the token may push",
		Requests:  Requests{Min: 1, Max: 3},
		Support:   Supported,
		Departures: []Departure{
			{
				Field: "Support(CapHasIssues)",
				Kind:  DiffersInShape,
				Says:  "varies by permission",
			},
			{
				Field: "Support(CapCanPush)",
				Kind:  DiffersInShape,
				Says:  "from a role integer, held to the token's scopes",
			},
			{
				Field: "Support(CapHasIssues).Evidence",
				Kind:  CannotSupply,
				Says:  "no source on the row, anonymous",
			},
			{
				Field: "error, scope insufficient",
				Kind:  NotMeasured,
				Says:  "no refusal on a public project outside the token's group, which a fine-grained token reads without a permission and which answered 200 with its permission object; a private project outside it is unmeasured, needs a private project outside the token's group that the account can read",
			},
		},
	},
	{
		Method:    "Client.RepoAffordances",
		Product:   Gitea,
		Variants:  []Variant{{Name: "RepoAffordances", Row: "GET /repos/{owner}/{repo}"}},
		Rows:      []Row{{Name: "GET /repos/{owner}/{repo}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow}},
		Exercises: "GET /api/v1/repos/{owner}/{repo}, and where the repository moved, the one 301 its first read answers, followed to the new home the moved refusal names",
		Requests:  Requests{Min: 1, Max: 2},
		Support:   Supported,
	},
	{
		Method:    "Client.RepoAffordances",
		Product:   Forgejo,
		Variants:  []Variant{{Name: "RepoAffordances", Row: "GET /repos/{owner}/{repo}"}},
		Rows:      []Row{{Name: "GET /repos/{owner}/{repo}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow}},
		Exercises: "GET /api/v1/repos/{owner}/{repo}, and where the repository moved, the one 301 its first read answers, followed to the new home the moved refusal names",
		Requests:  Requests{Min: 1, Max: 2},
		Support:   Supported,
	},
	{
		Method:    "Client.BudgetState",
		Product:   GitHub,
		Exercises: "the signal riding every response the other operations already received",
		Requests:  Requests{},
		Support:   Supported,
		Departures: []Departure{
			{
				Field: "Remaining",
				Kind:  DiffersInShape,
				Says:  "the pool the last response drew on, which its X-RateLimit-Resource header names: core after a REST call, graphql after a document",
			},
		},
	},
	{
		Method:    "Client.BudgetState",
		Product:   GitLab,
		Exercises: "the signal riding every response the other operations already received",
		Requests:  Requests{},
		Support:   Supported,
		Departures: []Departure{
			{
				Field: "LastCost",
				Kind:  DiffersInShape,
				Says:  "queryComplexity.score; REST 1 per request",
			},
		},
	},
	{
		Method:    "Client.BudgetState",
		Product:   Gitea,
		Exercises: "nothing: this product sends no signal, so the neutral value is the answer",
		Requests:  Requests{},
		Support:   Supported,
		Departures: []Departure{
			{
				Field: "Remaining",
				Kind:  CannotSupply,
				Says:  "BudgetRemainingUnknown: no signal",
			},
			{
				Field: "Reset",
				Kind:  CannotSupply,
				Says:  "zero time: no signal",
			},
			{
				Field: "LastCost",
				Kind:  CannotSupply,
				Says:  "own per-call price",
			},
		},
	},
	{
		Method:    "Client.BudgetState",
		Product:   Forgejo,
		Exercises: "the signal riding every response the other operations already received",
		Requests:  Requests{},
		Support:   Supported,
		Departures: []Departure{
			{
				Field: "LastCost",
				Kind:  CannotSupply,
				Says:  "own per-call price",
			},
		},
	},
	{
		Method:   "owners.ReadByID",
		Package:  "github/owners",
		Product:  GitHub,
		Variants: []Variant{{Name: "owners.ReadByID", Row: "GET /user/{account_id}"}},
		Rows: []Row{
			{Name: "GET /user/{account_id}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectFollow, Floor: "3.9"},
			{Name: "GET /versions", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialOptional, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone},
		},
		Exercises: "GET /user/{account_id}, which answers a user or an organization by its account id, on GHES from 3.9; on the connection's first REST request, GET /versions first, which decides the API version pin",
		Requests:  Requests{Min: 1, Max: 2},
		Support:   Supported,
	},
	{
		Method:  "owners.ReadByID",
		Package: "github/owners",
		Product: GitLab,
		Support: Unsupported,
	},
	{
		Method:  "owners.ReadByID",
		Package: "github/owners",
		Product: Gitea,
		Support: Unsupported,
	},
	{
		Method:  "owners.ReadByID",
		Package: "github/owners",
		Product: Forgejo,
		Support: Unsupported,
	},
	{
		Method:   "owners.ReadPlan",
		Package:  "github/owners",
		Product:  GitHub,
		Variants: []Variant{{Name: "owners.ReadPlan", Row: "GET /orgs/{org}"}},
		Rows: []Row{
			{Name: "GET /orgs/{org}", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectFollow, Floor: "3.0", Needs: []string{"organization_plan"}},
			{Name: "GET /versions", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone},
		},
		Exercises: "GET /orgs/{org}, whose plan object GitHub answers only to the organization's owner or an App holding the organization plan permission; on the connection's first REST request, GET /versions first, which decides the API version pin",
		Requests:  Requests{Min: 1, Max: 2},
		Support:   Supported,
	},
	{
		Method:  "owners.ReadPlan",
		Package: "github/owners",
		Product: GitLab,
		Support: Unsupported,
	},
	{
		Method:  "owners.ReadPlan",
		Package: "github/owners",
		Product: Gitea,
		Support: Unsupported,
	},
	{
		Method:  "owners.ReadPlan",
		Package: "github/owners",
		Product: Forgejo,
		Support: Unsupported,
	},
}, withLastWords(issuesEntries()), withLastWords(myIssuesEntries()), issueWritesEntries(), issueEditsEntries(), labelsEntries(), checksEntries(), withLastWords(pullsEntries()), withLastWords(myPRsEntries()), pullWritesEntries(), pullEditsEntries(), mergeEntries(), runsEntries(), runWritesEntries(), releasesEntries(), repoReadsEntries(), reposWriteEntries(), actionsEntries(), appsEntries(), githubMergeEntries(), securityEntries(), attestationsEntries(), gitlabCIEntries(), gitlabMergeTrainEntries(), gitlabSecurityEntries(), giteaActionsEntries()))

// Throttle is one answer a product sends for its rate limit, which every
// operation on that product reports as KindRateLimited, with RetryAfter from the
// Retry-After header where the answer carries one.
//
// Header is the response header that makes the status a throttle, empty where
// the status alone does, and Value the value it carries, empty where any does.
type Throttle struct {
	Product Product
	Header  string
	Value   string
	// Message is the phrase the refusal's message member carries that makes the
	// status a throttle, or beside a Header a secondary one, matched in any
	// case, empty where no message does.
	Message string
	Says    string
	Status  int
	// Document reports an answer to a GraphQL document carrying errors and no
	// data, whose Message rides an envelope error's message.
	Document bool
}

// Throttles is every rate-limit answer the families map.
var Throttles = []Throttle{
	{
		Product: GitHub, Status: 403, Header: "X-RateLimit-Remaining", Value: "0",
		Says: "the primary or a secondary limit spent, with no budget left in the window",
	},
	{
		Product: GitHub, Status: 403, Header: "Retry-After",
		Says: "a secondary limit, whatever X-RateLimit-Remaining reads, " +
			"as [GitHub documents it](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api)",
	},
	{
		Product: GitHub, Status: 403, Message: "secondary rate limit",
		Says: "a secondary limit, whatever X-RateLimit-Remaining reads, where the answer carries no Retry-After",
	},
	{Product: GitHub, Status: 429, Says: "a primary or a secondary limit"},
	{
		Product: GitHub, Status: 200, Document: true, Header: "X-RateLimit-Remaining", Value: "0",
		Says: "a document's primary or secondary limit spent, with no budget left in the window " +
			"([GraphQL rate limits](https://docs.github.com/en/graphql/overview/rate-limits-and-query-limits-for-the-graphql-api#exceeding-the-rate-limit))",
	},
	{
		Product: GitHub, Status: 200, Document: true, Header: "Retry-After",
		Says: "a document's secondary limit, whatever X-RateLimit-Remaining reads",
	},
	{
		Product: GitHub, Status: 200, Document: true, Message: "secondary rate limit",
		Says: "a document's secondary limit, whatever X-RateLimit-Remaining reads",
	},
	{
		Product: GitHub, Status: 403, Document: true, Message: "secondary rate limit",
		Says: "a document's secondary limit, its message in the envelope's errors",
	},
	{
		Product: GitHub, Status: 403, Document: true, Header: "X-RateLimit-Remaining", Value: "0", Message: "secondary rate limit",
		Says: "a document's secondary limit with no budget left in the window, its message in the envelope's errors",
	},
	{
		Product: GitHub, Status: 429, Document: true, Header: "X-RateLimit-Remaining", Value: "0", Message: "secondary rate limit",
		Says: "a document's secondary limit with no budget left in the window, its message in the envelope's errors",
	},
	{Product: GitLab, Status: 429, Says: "a rate limit"},
	{
		Product: Gitea, Status: 403, Header: "RateLimit", Value: "r=0",
		Says: "a rate limit with no budget left in the window, the structured header's r parameter at 0",
	},
	{Product: Gitea, Status: 429, Says: "a rate limit"},
	{
		Product: Forgejo, Status: 403, Header: "RateLimit", Value: "r=0",
		Says: "a rate limit with no budget left in the window, the structured header's r parameter at 0",
	},
	{Product: Forgejo, Status: 429, Says: "a rate limit"},
}

// Figure is where one product's answers carry one rate-limit figure, which a
// failed answer's Error reports and which BudgetState's Pools and PoolOf read
// from every answer. Says carries the reading and its citation.
type Figure struct {
	Product Product
	// Field is the figure as Error names it, one of FigureFields.
	Field string
	// Header is the response header carrying the figure, empty where the
	// product's answers carry none, and Value a value it arrives with; on a
	// Pool row with no Header, Value is the name the reading gives it.
	Header string
	Value  string
	// Param is the parameter of Header's structured value carrying the figure,
	// empty where the whole value does.
	Param string
	// Message is a phrase of a refusal's message member that sets Secondary,
	// matched in any case, empty where none does.
	Message string
	Says    string
	// Relative reports a Reset counting seconds after the answer rather than
	// epoch seconds.
	Relative bool
}

// FigureFields is every figure a product's Figures row states, in rendering
// order.
var FigureFields = [...]string{"Pool", "Remaining", "Reset", "Secondary"}

// Figures is every product's rate-limit figures, one row per product per
// field.
var Figures = []Figure{
	{
		Product: GitHub, Field: "Pool", Header: "X-RateLimit-Resource", Value: "core",
		Says: "the pool the answer drew on, `core` for REST, `graphql` for documents and `search` for searches, named on a secondary limit too, which holds every pool " +
			"([rate limits](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api#checking-the-status-of-your-rate-limit))",
	},
	{Product: GitHub, Field: "Remaining", Header: "X-RateLimit-Remaining", Value: "0", Says: "the units left in that pool's window: requests on REST, points on documents"},
	{Product: GitHub, Field: "Reset", Header: "X-RateLimit-Reset", Value: "4102444800", Says: "the instant that window renews, in epoch seconds"},
	{
		Product: GitHub, Field: "Secondary", Header: "Retry-After", Value: "60", Message: "secondary rate limit",
		Says: "a secondary limit, set on a 403 or 429 carrying either signal whatever X-RateLimit-Remaining reads, and on a document's errors-only answer at 200 carrying either, its message in the envelope's errors " +
			"([rate limits](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api#about-secondary-rate-limits))",
	},
	{
		Product: GitLab, Field: "Pool", Header: "RateLimit-Name", Value: "throttle_authenticated_api",
		Says: "the throttle the request counted against, the most restrictive one: on gitlab.com `throttle_authenticated_api` for most routes " +
			"([response headers](https://docs.gitlab.com/administration/settings/user_and_ip_rate_limits/#response-headers))",
	},
	{Product: GitLab, Field: "Remaining", Header: "RateLimit-Remaining", Value: "0", Says: "the requests left in that throttle's window"},
	{Product: GitLab, Field: "Reset", Header: "RateLimit-Reset", Value: "4102444800", Says: "the instant that window renews, in epoch seconds"},
	{Product: GitLab, Field: "Secondary", Says: "never set: every limit this product answers names its throttle"},
	{Product: Gitea, Field: "Pool", Says: "empty: the product sends no budget signal (measured on gitea.com); `service`, the whole service, where an instance's proxy states a figure"},
	{Product: Gitea, Field: "Remaining", Says: "`BudgetRemainingUnknown`, since the product sends no budget signal"},
	{Product: Gitea, Field: "Reset", Says: "the zero time, since the product sends no budget signal"},
	{Product: Gitea, Field: "Secondary", Says: "never set: the product has no secondary limit"},
	{
		Product: Forgejo, Field: "Pool", Value: PoolService,
		Says: "`service`: the header's one figure is the whole service's, reported under no name, though the header names its policy (`baseline` on codeberg.org, measured)",
	},
	{
		Product: Forgejo, Field: "Remaining", Header: "RateLimit", Param: "r", Value: `"baseline";r=0;t=600`,
		Says: "the requests left in the window " +
			"([RateLimit header fields](https://datatracker.ietf.org/doc/draft-ietf-httpapi-ratelimit-headers/))",
	},
	{
		Product: Forgejo, Field: "Reset", Header: "RateLimit", Param: "t", Value: `"baseline";r=0;t=600`, Relative: true,
		Says: "the instant the window renews, counted in seconds after the answer, and the zero time where the header has no `t`",
	},
	{Product: Forgejo, Field: "Secondary", Says: "never set: the product has no secondary limit"},
}

// Standing is how far a product's published pacing figures hold on one of
// its instances. Each value is the evidence a capability answer states.
type Standing string

// The three standings.
const (
	Published        Standing = "the product publishes these secondary limits"
	AdministratorSet Standing = "set by the instance's administrator"
	Unpublished      Standing = "the product publishes no secondary limits of this kind"
)

// Window is Limit requests allowed per Per.
type Window struct {
	Limit int
	Per   time.Duration
}

// Pacing is the secondary limits a product publishes for its instances, or
// for the one Instance host where that host's differ. Every figure is zero
// unless Standing is Published. Says carries the citation.
type Pacing struct {
	Product     Product
	Instance    string
	Standing    Standing
	Says        string
	Writes      []Window
	CPU         time.Duration
	CPUGraphQL  time.Duration
	CPUWindow   time.Duration
	PointsREST  int
	PointsGraph int
	Concurrent  int
}

// githubSecondary is where GitHub lists its secondary limits.
const githubSecondary = "https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api#about-secondary-rate-limits"

// Pacings is every product's published pacing, github.com's figures among
// them, which GitHub says are subject to change without notice: a release
// updates them here.
var Pacings = []Pacing{
	{
		Product: GitHub, Instance: "github.com", Standing: Published,
		Says: "the figures GitHub lists under \"About secondary rate limits\" ([REST rate limits](" + githubSecondary + ")): " +
			"80 content-generating requests a minute and 500 an hour, 90 seconds of CPU time per 60 seconds of which 60 for GraphQL, " +
			"900 points a minute on REST and 2,000 on GraphQL, and 100 concurrent requests across both",
		Writes: []Window{{Limit: 80, Per: time.Minute}, {Limit: 500, Per: time.Hour}},
		CPU:    90 * time.Second, CPUGraphQL: 60 * time.Second, CPUWindow: 60 * time.Second,
		PointsREST: 900, PointsGraph: 2000, Concurrent: 100,
	},
	{
		Product: GitHub, Standing: AdministratorSet,
		Says: "rate limits are disabled by default on Enterprise Server, and its administrator may set primary and secondary limits " +
			"([Enterprise Server rate limits](https://docs.github.com/en/enterprise-server@3.19/rest/using-the-rest-api/rate-limits-for-the-rest-api))",
	},
	{
		Product: GitLab, Standing: Unpublished,
		Says: "an instance's throttles are request counts its administrator sets, with no table of secondary limits " +
			"([rate limits](https://docs.gitlab.com/administration/settings/user_and_ip_rate_limits/))",
	},
	{
		Product: Gitea, Standing: Unpublished,
		Says: "its API documentation states no secondary limits ([API usage](https://docs.gitea.com/development/api-usage))",
	},
	{
		Product: Forgejo, Standing: Unpublished,
		Says: "its API documentation states no secondary limits ([API usage](https://forgejo.org/docs/latest/user/api-usage/))",
	},
}

// PacingOf is product p's pacing on the instance at host: the row for host
// where the product has one, else the product's own.
func PacingOf(p Product, host string) Pacing {
	var own Pacing
	for i := range Pacings {
		switch row := Pacings[i]; {
		case row.Product != p:
		case row.Instance == host && host != "":
			return row
		case row.Instance == "":
			own = row
		}
	}
	return own
}

// Revalidation is what one product does with a conditional read of a REST route:
// the validators it sends, what a not-modified answer bills, and whether a
// document read can be revalidated. NotModifiedPrice is in the product's own
// units. Says carries the citation.
type Revalidation struct {
	Product          Product
	Validators       string
	Documents        string
	Says             string
	NotModifiedPrice int
}

// Revalidations is every product's conditional-read facts, which the read cache
// and the published prices follow.
var Revalidations = []Revalidation{
	{
		Product:    GitHub,
		Validators: "`ETag` on most REST routes, weak on the lists measured, and `Last-Modified` on many ([best practices](https://docs.github.com/en/rest/using-the-rest-api/best-practices-for-using-the-rest-api#use-conditional-requests-if-appropriate))",
		Documents:  "not revalidated: a document is a POST ([forming calls](https://docs.github.com/en/graphql/guides/forming-calls-with-graphql#communicating-with-graphql)), and conditional requests for unsafe methods are unsupported (best practices)",
		Says: "a not-modified answer to a conditional request made with an `Authorization` header does not count against the primary rate limit " +
			"([best practices](https://docs.github.com/en/rest/using-the-rest-api/best-practices-for-using-the-rest-api#use-conditional-requests-if-appropriate)); " +
			"measured with an authorized request, the answer carries `ETag`, `Vary`, `Cache-Control` and the `x-ratelimit-*` headers but no `Link` and no `X-OAuth-Scopes`, and two answers with one body and different `Link` headers carried one `ETag`, which therefore covers the body alone: " +
			"a revalidated page of a list whose body states no total continues wherever it is full, and the identity read, whose scopes ride that header, is never revalidated; " +
			"nor is a list page that can reach several organisations on a token that is not an App's, since a 304 cannot say whether SAML SSO still withholds an organisation ([SAML SSO](https://docs.github.com/en/rest/authentication/authenticating-to-the-rest-api#personal-access-tokens-and-saml-sso))",
		NotModifiedPrice: 0,
	},
	{
		Product:    GitLab,
		Validators: "a weak `ETag` on every REST read answered 200 with a body that sets no validator of its own, computed by Rack's ETag middleware over the body ([rack/etag.rb](https://github.com/rack/rack/blob/v2.2.23/lib/rack/etag.rb#L26-L63)), and no `Last-Modified` on the routes measured",
		Documents:  "not revalidated: a document is a POST; the ETag polling GitLab documents serves its own frontend routes ([polling](https://docs.gitlab.com/ee/development/polling.html))",
		Says: "a not-modified answer is billed like any request ([rate limits](https://docs.gitlab.com/administration/settings/user_and_ip_rate_limits/)); " +
			"measured with an authenticated request, `ratelimit-observed` rose across a 304 that carried `link`, `x-next-page`, `x-total` and `x-total-pages` as the 200 did, so revalidation saves the body's transfer, not the request",
		NotModifiedPrice: 1,
	},
	{
		Product:          Gitea,
		Validators:       "none on the JSON API: its writer sets only `Content-Type` ([services/context/base.go](https://github.com/go-gitea/gitea/blob/v28.1.0/services/context/base.go#L114-L120)); the raw, media and archive download routes send them ([routers/common/serve.go](https://github.com/go-gitea/gitea/blob/v28.1.0/routers/common/serve.go#L20-L21), [routers/api/v1/repo/file.go](https://github.com/go-gitea/gitea/blob/v28.1.0/routers/api/v1/repo/file.go#L141), [services/repository/archiver/archiver.go](https://github.com/go-gitea/gitea/blob/v28.1.0/services/repository/archiver/archiver.go#L355-L408)), and this library reads none of them; measured on gitea.com",
		Documents:        "no GraphQL API: the API is the REST surface its swagger describes ([API usage](https://docs.gitea.com/development/api-usage)), mounted at `/api/v1` with no GraphQL route beside it ([routers/init.go](https://github.com/go-gitea/gitea/blob/v28.1.0/routers/init.go#L183-L185))",
		Says:             "no validator rides a JSON answer, so no read is revalidated, no not-modified answer arises, and the cache stays inert; the price of 1 is this library's own for a product whose API documentation states no exemption ([API usage](https://docs.gitea.com/development/api-usage)), and the product sends no budget signal (measured)",
		NotModifiedPrice: 1,
	},
	{
		Product:          Forgejo,
		Validators:       "none on the JSON API: its writer sets only `Content-Type` ([services/context/base.go](https://codeberg.org/forgejo/forgejo/src/tag/v16.0.5/services/context/base.go#L137-L148)); the raw, media and archive download routes send them ([routers/common/serve.go](https://codeberg.org/forgejo/forgejo/src/tag/v16.0.5/routers/common/serve.go#L18-L19), [routers/api/v1/repo/file.go](https://codeberg.org/forgejo/forgejo/src/tag/v16.0.5/routers/api/v1/repo/file.go#L147) and [#L371-L374](https://codeberg.org/forgejo/forgejo/src/tag/v16.0.5/routers/api/v1/repo/file.go#L371-L374)), and this library reads none of them; measured on codeberg.org",
		Documents:        "no GraphQL API: the API is the REST surface its swagger describes ([API usage](https://forgejo.org/docs/latest/user/api-usage/)), mounted at `/api/v1` and `/api/forgejo/v1`, both REST ([routers/init.go](https://codeberg.org/forgejo/forgejo/src/tag/v16.0.5/routers/init.go#L180-L181))",
		Says:             "no validator rides a JSON answer, so no read is revalidated, no not-modified answer arises, and the cache stays inert; the price of 1 is this library's own for a product whose API documentation states no exemption ([API usage](https://forgejo.org/docs/latest/user/api-usage/)), and codeberg.org meters every request (`ratelimit: \"baseline\";r=1999;t=600`, measured)",
		NotModifiedPrice: 1,
	},
}

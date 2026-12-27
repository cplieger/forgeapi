package gen

import (
	"bytes"
	"errors"
	"flag"
	"go/importer"
	"go/token"
	"go/types"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// update is passed by the go:generate directive in doc.go.
var update = flag.Bool("update", false, "write the generated files instead of comparing them")

// moduleDir is the module root seen from this package's directory, where go test
// runs a test.
const moduleDir = "../.."

const modulePath = "github.com/cplieger/forgeapi/v3"

// TestGeneratedFilesAreCurrent is the stale-output gate: it renders every output
// into memory from its source and fails when one differs from the file on disk,
// so a generated block edited by hand and a source changed without a
// regeneration are the same failure. With -update it writes them instead. An
// extension package whose directory is absent renders nothing: the root's
// slice gate runs on a tree without it.
func TestGeneratedFilesAreCurrent(t *testing.T) {
	// An os.Root on the module keeps every read and write inside it.
	root, err := os.OpenRoot(moduleDir)
	if err != nil {
		t.Fatalf("Setup: os.OpenRoot(%q): %v", moduleDir, err)
	}
	defer root.Close()
	current := map[string][]byte{}
	for _, file := range methodFiles {
		src, err := root.ReadFile(file)
		if err != nil {
			t.Fatalf("Setup: reading %s: %v", file, err)
		}
		current[file] = src
	}
	outputs := map[string][]byte{supportFile: renderSupport()}
	for _, pkg := range packages() {
		files, err := fs.ReadDir(root.FS(), pkg)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatalf("Setup: reading %s: %v", pkg, err)
		}
		for _, f := range files {
			name := f.Name()
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || name == opsFile {
				continue
			}
			if current[pkg+"/"+name], err = root.ReadFile(pkg + "/" + name); err != nil {
				t.Fatalf("Setup: reading %s/%s: %v", pkg, name, err)
			}
		}
		if rendered, err := renderOps(pkg); err != nil {
			t.Errorf("renderOps(%s) = %v, want a rendered file", pkg, err)
		} else {
			outputs[pkg+"/"+opsFile] = rendered
		}
	}
	codesSrc, err := root.ReadFile(codesSource)
	if err != nil {
		t.Fatalf("Setup: reading %s: %v", codesSource, err)
	}
	if rendered, err := renderCodes(codesSrc); err != nil {
		t.Errorf("renderCodes(%s) = %v, want a rendered file", codesSource, err)
	} else {
		outputs[codesFile] = rendered
	}
	capsSrc, err := root.ReadFile(capsSource)
	if err != nil {
		t.Fatalf("Setup: reading %s: %v", capsSource, err)
	}
	if rendered, err := renderCapabilities(capsSrc); err != nil {
		t.Errorf("renderCapabilities(%s) = %v, want a rendered file", capsSource, err)
	} else {
		outputs[capabilitiesFile] = rendered
	}
	rendered, err := renderMethods(current)
	if err != nil {
		t.Errorf("renderMethods(%v) = %v, want the rendered files", methodFiles, err)
	}
	maps.Copy(outputs, rendered)
	for name, want := range outputs {
		if *update {
			if err := write(root, name, want); err != nil {
				t.Errorf("write(%s) = %v, want the file written", name, err)
			}
			continue
		}
		held, err := root.ReadFile(name)
		if err != nil {
			t.Fatalf("Setup: reading %s: %v", name, err)
		}
		if !bytes.Equal(held, want) {
			t.Errorf("%s is stale: %s\n\trun go generate ./... from the module root", name, firstDifference(held, want))
		}
	}
}

// write leaves a file whose content already matches untouched, so a generate run
// over an up-to-date tree changes no timestamp.
func write(root *os.Root, name string, want []byte) error {
	got, err := root.ReadFile(name)
	if err == nil && bytes.Equal(got, want) {
		return nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return root.WriteFile(name, want, 0o600)
}

// TestEveryEntryRenders exercises the renderers over the whole table rather than
// over the one file, so an entry whose rendering would fail is a failure here
// even while client.go happens to match.
func TestEveryEntryRenders(t *testing.T) {
	for _, method := range methods() {
		got, err := block(method)
		if err != nil {
			t.Errorf("block(%q) = %v, want a rendered block", method, err)
			continue
		}
		if !strings.HasPrefix(got, marker+"\n") {
			t.Errorf("block(%q) does not open with %q", method, marker)
		}
		for line := range strings.SplitSeq(strings.TrimSuffix(got, "\n"), "\n") {
			if !strings.HasPrefix(line, comment) {
				t.Errorf("block(%q) has the non-comment line %q", method, line)
			}
		}
	}
}

// firstDifference reports where two renderings part company, by line, because a
// byte offset in a 50,000-byte file tells the reader nothing about which method
// moved.
func firstDifference(held, want []byte) string {
	a := strings.Split(string(held), "\n")
	b := strings.Split(string(want), "\n")
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			return "line " + itoa(i+1) + "\n\ton disk: " + quoted(a[i]) + "\n\trendered: " + quoted(b[i])
		}
	}
	return "on disk " + itoa(len(a)) + " lines, rendered " + itoa(len(b))
}

func quoted(line string) string {
	return "\"" + strings.TrimSpace(line) + "\""
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	var digits []byte
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}

// TestPriceSpellsThePerNameFigures holds the price line to the figures a label
// change publishes, beside one figure of each other kind for contrast.
func TestPriceSpellsThePerNameFigures(t *testing.T) {
	cases := []struct {
		name     string
		want     string
		requests spec.Requests
	}{
		{name: "a_fixed_call", requests: spec.Requests{Min: 2, Max: 2}, want: "2 requests"},
		{name: "a_range_plus_one_per_name", requests: spec.Requests{Min: 0, Max: 1, PerName: 1, Named: "label name"}, want: "0 to 1 request plus one per label name"},
		{name: "a_range_plus_up_to_one_per_name", requests: spec.Requests{Min: 1, Max: 2, PerNameCeiling: 1, Named: "label name"}, want: "1 to 2 requests plus up to one per label name"},
		{name: "a_fixed_and_a_ceiling_per_name", requests: spec.Requests{Min: 1, Max: 1, PerName: 1, PerNameCeiling: 2, Named: "label name"}, want: "1 request plus one to 3 per label name"},
		{name: "per_name_alone", requests: spec.Requests{PerName: 1, Named: "label name"}, want: "one request per label name"},
		{name: "a_ceiling_per_name_alone", requests: spec.Requests{PerNameCeiling: 1, Named: "label name"}, want: "up to one request per label name"},
		{name: "two_per_name_alone", requests: spec.Requests{PerName: 2, Named: "label name"}, want: "2 requests per label name"},
		{name: "per_row_and_per_name", requests: spec.Requests{Min: 1, Max: 1, PerItem: 1, PerName: 1, Named: "label name"}, want: "1 request plus one per row plus one per label name"},
		{name: "nothing", requests: spec.Requests{}, want: "no request"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := price(tc.requests); got != tc.want {
				t.Errorf("price(%+v) = %q, want %q", tc.requests, got, tc.want)
			}
		})
	}
}

// TestRootConstantsAreTheirInternalTwins holds the root's generated constants to
// internal/codes by resolved value: every code X is the root's CodeX, every Kind
// member is the ErrorKind member of its name, and neither side has a constant
// the other lacks.
func TestRootConstantsAreTheirInternalTwins(t *testing.T) {
	imp := exportImporter(t)
	rootPkg, err := imp.Import(modulePath)
	if err != nil {
		t.Fatalf("Setup: importing the root: %v", err)
	}
	codesPkg, err := imp.Import(modulePath + "/internal/codes")
	if err != nil {
		t.Fatalf("Setup: importing internal/codes: %v", err)
	}
	internalSide := map[string]string{}
	for _, name := range codesPkg.Scope().Names() {
		c, ok := codesPkg.Scope().Lookup(name).(*types.Const)
		if !ok {
			continue
		}
		if named, ok := c.Type().(*types.Named); ok && named.Obj().Name() == kindType {
			internalSide[name] = c.Val().ExactString()
			continue
		}
		internalSide["Code"+name] = c.Val().ExactString()
	}
	rootSide := map[string]string{}
	for _, name := range rootPkg.Scope().Names() {
		c, ok := rootPkg.Scope().Lookup(name).(*types.Const)
		if !ok || !c.Exported() {
			continue
		}
		named, isNamed := c.Type().(*types.Named)
		isKind := isNamed && named.Obj().Name() == "ErrorKind"
		if isKind || !isNamed && strings.HasPrefix(name, "Code") {
			rootSide[name] = c.Val().ExactString()
		}
	}
	for _, name := range slices.Sorted(maps.Keys(internalSide)) {
		if got, ok := rootSide[name]; !ok {
			t.Errorf("the root has no %s for internal/codes' twin", name)
		} else if got != internalSide[name] {
			t.Errorf("root %s = %s, internal/codes' twin = %s", name, got, internalSide[name])
		}
	}
	for _, name := range slices.Sorted(maps.Keys(rootSide)) {
		if _, ok := internalSide[name]; !ok {
			t.Errorf("the root declares %s and internal/codes has no twin for it", name)
		}
	}
}

// exportImporter resolves the module's packages from the export data the go
// command builds for them.
func exportImporter(t *testing.T) types.Importer {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "go", "list", "-export", "-deps", "-f",
		`{{.ImportPath}}{{"\t"}}{{.Export}}`, modulePath).Output()
	if err != nil {
		t.Fatalf("Setup: go list -export: %v", err)
	}
	exports := map[string]string{}
	for line := range strings.Lines(string(out)) {
		path, export, _ := strings.Cut(strings.TrimSpace(line), "\t")
		exports[path] = export
	}
	return importer.ForCompiler(token.NewFileSet(), "gc", func(path string) (io.ReadCloser, error) {
		return os.Open(exports[path])
	})
}

// TestPredictedPointsFollowsGitHubsRule holds the prediction to GitHub's
// worked example and to the forms a document spells a connection in.
func TestPredictedPointsFollowsGitHubsRule(t *testing.T) {
	cases := []struct {
		name string
		text string
		want int
	}{
		{
			// GitHub's own example: 1 + 100 + 5,000 requests, which GitHub
			// rounds to 51 and the estimate rounds up.
			name: "githubs_worked_example",
			text: `query { viewer { login repositories(first: 100) { edges { node { id
				issues(first: 50) { edges { node { id labels(first: 60) { edges { node { id name } } } } } } } } } } }`,
			want: 52,
		},
		{name: "no_connection", text: `query { viewer { login } rateLimit { cost } }`, want: 1},
		{name: "a_variable_at_the_limit", text: `query($n: Int!) { a(first: $n) { b(last: 10) { c(first: 5) { x } } } }`, want: 12},
		{name: "a_directive_keeps_the_connection", text: `query($n: Int!, $s: Boolean!) { a(first: $n) @include(if: $s) { b(first: 2) { x } } }`, want: 2},
		{name: "strings_and_comments_are_skipped", text: "query { # first: 900 {\n a(first: 2, q: \"last: 900 {\") { x } }", want: 1},
		// 1 request for the repositories at the variable's limit of 100, and
		// 100 for each one's topics.
		{name: "repo_owned", text: documents["RepoOwned"], want: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := predictedPoints(tc.text)
			if err != nil || got != tc.want {
				t.Errorf("predictedPoints = (%d, %v), want (%d, nil)", got, err, tc.want)
			}
		})
	}
	for name, text := range map[string]string{
		"a_fragment_spread":  `query { viewer { ...Fields } }`,
		"an_unclosed_select": `query { viewer { login }`,
		"a_stray_close":      `query { viewer } }`,
		"a_literal_argument": `query { a(first: many) { x } }`,
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := predictedPoints(text); err == nil {
				t.Errorf("predictedPoints = %d, nil, want an error", got)
			}
		})
	}
}

// TestAPullRequestPageCountsItsReviewRequests holds the PRList document to
// GitHub's request count: a page of 25 rows asks pullRequests once and, per
// row, labels, assignees, reviews, review requests, the last comment and
// review, the last commit and its one context, 201 requests, which GitHub's rule rounds to 2 points
// (https://docs.github.com/en/graphql/overview/rate-limits-and-query-limits-for-the-graphql-api#primary-rate-limit).
func TestAPullRequestPageCountsItsReviewRequests(t *testing.T) {
	toks := tokens(strings.Replace(documents["PRList"], "first: $first", "first: 25", 1))
	var w walk
	for i := 0; i < len(toks); i++ {
		next, err := w.step(toks, i)
		if err != nil {
			t.Fatalf("walking PRList: %v", err)
		}
		i = next
	}
	if w.requests != 201 || (w.requests+50)/100 != 2 {
		t.Errorf("PRList at 25 rows counts %d requests, want 201 at 2 points", w.requests)
	}
}

// TestEveryRowIsDeclared holds every entry's rows to the check go generate
// runs first, and that check to each refusal it owes.
func TestEveryRowIsDeclared(t *testing.T) {
	if err := declarations(); err != nil {
		t.Error(err)
	}
	read := spec.Row{Name: "GET /x", Exchange: spec.ExchangeRead, Replay: spec.ReplayRead, Credential: spec.CredentialRequired, Pool: spec.PoolCore, Estimate: 1, Redirect: spec.RedirectFollow}
	with := func(edit func(*spec.Row)) spec.Row {
		row := read
		edit(&row)
		return row
	}
	preflight := with(func(r *spec.Row) { r.Exchange, r.Replay = spec.ExchangePreflight, spec.ReplayRead })
	served := with(func(r *spec.Row) { r.Name, r.Credential = "GET /y", spec.CredentialOptional })
	refused := map[string]spec.Entry{
		"no_row":            {Requests: spec.Requests{Max: 1}},
		"no_kind":           {Rows: []spec.Row{with(func(r *spec.Row) { r.Exchange = "" })}},
		"no_replay":         {Rows: []spec.Row{with(func(r *spec.Row) { r.Replay = "" })}},
		"a_resent_mint":     {Rows: []spec.Row{with(func(r *spec.Row) { r.Exchange = spec.ExchangeMint })}},
		"a_write_read_over": {Rows: []spec.Row{with(func(r *spec.Row) { r.Exchange = spec.ExchangeWrite })}},
		"a_read_sent_once":  {Rows: []spec.Row{with(func(r *spec.Row) { r.Replay = spec.ReplayOnce })}},
		"no_pool":           {Rows: []spec.Row{with(func(r *spec.Row) { r.Pool = "" })}},
		"no_estimate":       {Rows: []spec.Row{with(func(r *spec.Row) { r.Estimate = 0 })}},
		"no_redirect":       {Rows: []spec.Row{with(func(r *spec.Row) { r.Redirect = "" })}},
		"no_credential":     {Rows: []spec.Row{with(func(r *spec.Row) { r.Credential = "" })}},
		"a_credentialless_row_resent": {Rows: []spec.Row{with(func(r *spec.Row) {
			r.Credential = spec.CredentialNever
		})}},
		"an_anonymous_variant_beside_a_credentialed_row": {
			Variants: []spec.Variant{{Name: "X", Row: "GET /y"}}, Rows: []spec.Row{served, read},
		},
		"a_write_that_follows": {Rows: []spec.Row{with(func(r *spec.Row) {
			r.Exchange, r.Replay = spec.ExchangeWrite, spec.ReplayNone
		})}},
		"a_variant_on_no_row": {
			Variants: []spec.Variant{{Name: "X", Row: "GET /y"}}, Rows: []spec.Row{read},
		},
		"an_uncounted_preflight":    {Rows: []spec.Row{preflight}},
		"a_count_with_no_preflight": {Rows: []spec.Row{read}, Preflights: 1},
		"a_document_off_its_prediction": {Product: spec.GitHub, Rows: []spec.Row{with(func(r *spec.Row) {
			r.Name, r.Document, r.Estimate = "RepoOwned", true, 1
		})}},
	}
	for _, key := range []string{"private_token", "access_token", "job_token", "sudo", "token"} {
		refused["a_query_key_"+key] = spec.Entry{Rows: []spec.Row{with(func(r *spec.Row) { r.Query = []string{"page", key} })}}
	}
	list := func(name string, spans spec.Spans) spec.Row {
		return with(func(r *spec.Row) { r.Name, r.Query, r.Spans = name, []string{"page", "per_page"}, spans })
	}
	refused["a_user_list_stating_no_reach"] = spec.Entry{Product: spec.GitHub, Rows: []spec.Row{list("GET /user/x", "")}}
	refused["a_search_list_stating_no_reach"] = spec.Entry{Product: spec.GitHub, Rows: []spec.Row{list("GET /search/x", "")}}
	refused["an_unknown_reach"] = spec.Entry{Product: spec.GitHub, Rows: []spec.Row{list("GET /user/x", "many")}}
	refused["a_reach_on_another_product"] = spec.Entry{Product: spec.GitLab, Rows: []spec.Row{list("GET /user/x", spec.SpansOwners)}}
	refused["a_reach_on_a_row_that_does_not_page"] = spec.Entry{Product: spec.GitHub, Rows: []spec.Row{with(func(r *spec.Row) {
		r.Name, r.Spans = "GET /user/x", spec.SpansOne
	})}}
	for name, e := range refused {
		t.Run(name, func(t *testing.T) {
			if err := entryDeclared(&e); err == nil {
				t.Errorf("entryDeclared(%+v) = nil, want a refusal", e)
			}
		})
	}
	t.Run("a_write_that_follows_none", func(t *testing.T) {
		e := spec.Entry{Rows: []spec.Row{with(func(r *spec.Row) {
			r.Exchange, r.Replay, r.Redirect = spec.ExchangeWrite, spec.ReplayNone, spec.RedirectNone
		})}}
		if err := entryDeclared(&e); err != nil {
			t.Errorf("entryDeclared = %v, want nil", err)
		}
	})
	t.Run("a_credentialed_variant_beside_an_anonymous_one", func(t *testing.T) {
		e := spec.Entry{Variants: []spec.Variant{{Name: "X:a", Row: "GET /y"}, {Name: "X:b", Row: "GET /x"}}, Rows: []spec.Row{served, read}}
		if err := entryDeclared(&e); err != nil {
			t.Errorf("entryDeclared = %v, want nil", err)
		}
	})
	t.Run("a_credentialless_row_sent_once_beside_an_anonymous_start", func(t *testing.T) {
		never := with(func(r *spec.Row) { r.Name, r.Credential, r.Replay = "GET /z", spec.CredentialNever, spec.ReplayNone })
		e := spec.Entry{Variants: []spec.Variant{{Name: "X", Row: "GET /y"}}, Rows: []spec.Row{served, never}}
		if err := entryDeclared(&e); err != nil {
			t.Errorf("entryDeclared = %v, want nil", err)
		}
	})
	for name, e := range map[string]spec.Entry{
		"a_user_list_spanning_owners":    {Product: spec.GitHub, Rows: []spec.Row{list("GET /user/x", spec.SpansOwners)}},
		"a_user_list_reaching_one_owner": {Product: spec.GitHub, Rows: []spec.Row{list("GET /user/x", spec.SpansOne)}},
		"an_owner_list_stating_no_reach": {Product: spec.GitHub, Rows: []spec.Row{list("GET /orgs/{owner}/x", "")}},
		"a_user_list_on_another_product": {Product: spec.Gitea, Rows: []spec.Row{list("GET /user/x", "")}},
	} {
		t.Run(name, func(t *testing.T) {
			if err := entryDeclared(&e); err != nil {
				t.Errorf("entryDeclared = %v, want nil", err)
			}
		})
	}
	t.Run("a_counted_preflight", func(t *testing.T) {
		e := spec.Entry{Rows: []spec.Row{read, preflight}, Preflights: 1}
		if err := entryDeclared(&e); err != nil {
			t.Errorf("entryDeclared = %v, want nil", err)
		}
	})
}

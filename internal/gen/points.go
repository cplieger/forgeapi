package gen

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// documents is the text of every GitHub document a row names.
var documents = map[string]string{
	githubwire.RepoOwned.Name: githubwire.RepoOwned.Text, githubwire.IssueMine.Name: githubwire.IssueMine.Text, githubwire.RepoLabels.Name: githubwire.RepoLabels.Text, githubwire.CommitRollup.Name: githubwire.CommitRollup.Text, githubwire.PRList.Name: githubwire.PRList.Text, githubwire.PRRead.Name: githubwire.PRRead.Text, githubwire.PRMine.Name: githubwire.PRMine.Text,
	githubwire.MarkReady.Name: githubwire.MarkReady.Text, githubwire.ConvertToDraft.Name: githubwire.ConvertToDraft.Text, githubwire.UpdateBranch.Name: githubwire.UpdateBranch.Text,
	githubwire.PRListEnterprise.Name: githubwire.PRListEnterprise.Text, githubwire.PRReadEnterprise.Name: githubwire.PRReadEnterprise.Text, githubwire.PRMineEnterprise.Name: githubwire.PRMineEnterprise.Text,
	githubwire.MergeTarget.Name: githubwire.MergeTarget.Text, githubwire.MergeTargetEnterprise.Name: githubwire.MergeTargetEnterprise.Text, githubwire.EnableAutoMerge.Name: githubwire.EnableAutoMerge.Text,
	githubwire.MergeState.Name: githubwire.MergeState.Text, githubwire.DisableAutoMerge.Name: githubwire.DisableAutoMerge.Text,
}

// connectionLimit is the most rows GitHub lets a connection's first or last
// argument ask for, which a variable argument is predicted at
// (https://docs.github.com/en/graphql/overview/rate-limits-and-query-limits-for-the-graphql-api#node-limit).
const connectionLimit = 100

// declarations fails on the first entry whose rows do not declare every
// exchange it sends: a variant starting on no row of its entry, a row with no
// exchange kind, replay, credential or redirect policy, pool or estimate, an
// anonymous variant beside a row needing the credential, a replay
// its kind never takes, a write that follows a redirect, a query key a forge
// reads as a credential, a preflight count that is not the entry's, or a
// GitHub document whose estimate is not its prediction.
func declarations() error {
	all := slices.Concat(spec.Table, spec.Versions)
	for i := range all {
		e := &all[i]
		if err := entryDeclared(e); err != nil {
			return fmt.Errorf("%s on %s: %w", e.Method, e.Product, err)
		}
	}
	return nil
}

func entryDeclared(e *spec.Entry) error {
	if e.Requests.Max > 0 && len(e.Rows) == 0 {
		return errors.New("sends requests and declares no row")
	}
	for _, v := range e.Variants {
		if _, ok := e.Row(v.Row); !ok {
			return fmt.Errorf("variant %q starts on %q, no row of the entry", v.Name, v.Row)
		}
	}
	if err := credentialDeclared(e); err != nil {
		return err
	}
	preflights := false
	for j := range e.Rows {
		row := &e.Rows[j]
		if err := errors.Join(declaredRow(e.Product, row), redirectDeclared(row), spansDeclared(e.Product, row)); err != nil {
			return fmt.Errorf("row %q: %w", row.Name, err)
		}
		preflights = preflights || row.Exchange == spec.ExchangePreflight
	}
	if preflights != (e.Preflights > 0) || e.Preflights < 0 {
		return fmt.Errorf("counts %d preflights, and a preflight row is declared: %t", e.Preflights, preflights)
	}
	return nil
}

// credentialDeclared refuses a row with no credential policy, a row sending
// no credential with a 401 replay, and an entry with a variant served
// anonymously whose other rows are not: an anonymous
// connection is refused at a call's first row, so a later row needing the
// credential would be refused after something was sent.
func credentialDeclared(e *spec.Entry) error {
	starts, served := map[string]bool{}, false
	for _, v := range e.Variants {
		starts[v.Row] = true
		if row, ok := e.Row(v.Row); ok && row.Credential != spec.CredentialRequired {
			served = true
		}
	}
	for j := range e.Rows {
		row := &e.Rows[j]
		switch {
		case !slices.Contains([]spec.Credential{spec.CredentialRequired, spec.CredentialOptional, spec.CredentialNever}, row.Credential):
			return fmt.Errorf("row %q: declares credential %q, no policy", row.Name, row.Credential)
		case row.Credential == spec.CredentialNever && row.Replay != spec.ReplayNone:
			return fmt.Errorf("row %q: sends no credential, so a 401 replay of it sends nothing new", row.Name)
		case served && !starts[row.Name] && row.Credential == spec.CredentialRequired:
			return fmt.Errorf("row %q: needs the credential on an entry a variant serves anonymously", row.Name)
		}
	}
	return nil
}

// credentialKeys are the query keys a forge reads as a credential or as
// impersonation: GitLab's private_token, access_token, job_token and sudo
// (docs.gitlab.com/api/rest/authentication), the Gitea family's token,
// access_token and sudo (Gitea routers/api/v1/api.go). No row declares one,
// so no redirect hop carrying one is followed.
var credentialKeys = []string{"private_token", "access_token", "job_token", "sudo", "token"}

func redirectDeclared(row *spec.Row) error {
	switch {
	case row.Redirect != spec.RedirectFollow && row.Redirect != spec.RedirectNone:
		return fmt.Errorf("declares redirect %q, no policy", row.Redirect)
	case row.Exchange == spec.ExchangeWrite && row.Redirect == spec.RedirectFollow:
		return errors.New("a write row never follows a redirect")
	}
	for _, key := range row.Query {
		if slices.Contains(credentialKeys, key) {
			return fmt.Errorf("declares query key %q, which a forge reads as a credential", key)
		}
	}
	return nil
}

// spansDeclared refuses a GitHub REST list row under /user/ or /search/
// that does not state whether its page spans owners, and a reach stated on
// any other row: such a page is sent unconditional on a token that is not an
// App's, so an unstated one would be revalidated where SAML SSO can withhold
// an organisation's rows.
func spansDeclared(p spec.Product, row *spec.Row) error {
	list := p == spec.GitHub && !row.Document && slices.Contains(row.Query, "per_page")
	switch {
	case !list && row.Spans != "":
		return fmt.Errorf("states owner reach %q on a row that is no GitHub REST list", row.Spans)
	case row.Spans != "" && row.Spans != spec.SpansOwners && row.Spans != spec.SpansOne:
		return fmt.Errorf("states owner reach %q, no reach", row.Spans)
	case list && row.Spans == "" && (strings.HasPrefix(row.Name, "GET /user/") || strings.HasPrefix(row.Name, "GET /search/")):
		return errors.New("a GitHub REST list under /user/ or /search/ states no owner reach")
	}
	return nil
}

func declaredRow(p spec.Product, row *spec.Row) error {
	switch {
	case !slices.Contains([]spec.Exchange{spec.ExchangeRead, spec.ExchangePreflight, spec.ExchangeWrite, spec.ExchangeMint}, row.Exchange):
		return fmt.Errorf("declares exchange %q, no kind", row.Exchange)
	case !slices.Contains([]spec.Replay{spec.ReplayNone, spec.ReplayRead, spec.ReplayOnce}, row.Replay):
		return fmt.Errorf("declares replay %q, no policy", row.Replay)
	case row.Exchange == spec.ExchangeMint && row.Replay != spec.ReplayNone,
		row.Exchange == spec.ExchangeWrite && row.Replay == spec.ReplayRead,
		row.Exchange != spec.ExchangeWrite && row.Replay == spec.ReplayOnce:
		return fmt.Errorf("a %s row never takes replay %q", row.Exchange, row.Replay)
	case row.Pool == "":
		return errors.New("names no pool")
	case row.Estimate < 1:
		return errors.New("no estimate stated")
	case !row.Document || p != spec.GitHub:
		return nil
	}
	text, ok := documents[row.Name]
	if row.Text != "" {
		text, ok = widest(row), true
	}
	if !ok {
		return fmt.Errorf("%q is no document this package reads", row.Name)
	}
	predicted, err := predictedPoints(text)
	if err != nil {
		return fmt.Errorf("document %q: %w", row.Name, err)
	}
	if predicted != row.Estimate {
		return fmt.Errorf("estimates %d, its document predicts %d", row.Estimate, predicted)
	}
	return nil
}

// widest is a document row's text at its most aliases, which its estimate
// is held to: the seam's expansion of the repeated block, Max times, with
// each slot at every member it takes.
func widest(row *spec.Row) string {
	text := row.Text
	for i := range row.Slots {
		s := &row.Slots[i]
		lit := s.Arg + `: "` + s.GlobalID + `1"`
		if s.GlobalID == "" {
			lit = s.Arg + ": " + s.Members[0]
		}
		if s.List {
			lit = s.Arg + ": [" + strings.Join(s.Members, ", ") + "]"
		}
		text = strings.ReplaceAll(text, "{"+s.Name+"}", lit)
	}
	if row.Repeat == nil {
		return text
	}
	blocks, decls := make([]string, row.Repeat.Max), make([]string, row.Repeat.Max)
	for i := range row.Repeat.Max {
		idx := strconv.Itoa(i)
		blocks[i] = strings.ReplaceAll(row.Repeat.Block, "{i}", idx)
		decls[i] = "$" + row.Repeat.Var + idx + ": Int!"
	}
	text = strings.Replace(text, "{repeat}", strings.Join(blocks, "\n"), 1)
	return strings.Replace(text, "{repeat-vars}", strings.Join(decls, ", "), 1)
}

// predictedPoints is GitHub's prediction of a query's primary points: the
// requests each connection needs with every first or last argument at its
// value or, for a variable, at [connectionLimit], summed and divided by 100,
// at least 1 (GraphQL "Rate limits and query limits", "Predicting the point
// value of a query"). GitHub rounds to the nearest whole number; this rounds
// up, so the estimate a reservation holds is never below the prediction.
func predictedPoints(text string) (int, error) {
	toks := tokens(text)
	var w walk
	for i := 0; i < len(toks); i++ {
		next, err := w.step(toks, i)
		if err != nil {
			return 0, err
		}
		i = next
	}
	if len(w.stack) != 0 {
		return 0, fmt.Errorf("%d selection(s) never close", len(w.stack))
	}
	return max(1, (w.requests+99)/100), nil
}

// walk is a prediction's position: the requests counted, each open
// selection's multiplier, and the limit of a field whose selection may open
// next.
type walk struct {
	stack    []int
	requests int
	pending  int
}

// step reads toks[i] and answers the index of the last token it consumed.
func (w *walk) step(toks []string, i int) (int, error) {
	limit := w.pending
	w.pending = 0
	switch toks[i] {
	case "(":
		end, args, err := arguments(toks, i)
		w.pending = max(limit, args)
		return end, err
	case "@":
		// A directive between a field's arguments and its selection keeps
		// the field's limit.
		w.pending = limit
		return i + 1, nil
	case "{":
		outer := 1
		if len(w.stack) > 0 {
			outer = w.stack[len(w.stack)-1]
		}
		if limit > 0 {
			w.requests += outer
			outer *= limit
		}
		w.stack = append(w.stack, outer)
	case "}":
		if len(w.stack) == 0 {
			return i, fmt.Errorf("a selection closes at token %d that never opened", i)
		}
		w.stack = w.stack[:len(w.stack)-1]
	case "...":
		if i+1 < len(toks) && toks[i+1] != "on" {
			return i, fmt.Errorf("the fragment spread %q is not predicted", toks[i+1])
		}
	}
	return i, nil
}

// arguments reads the argument list opening at toks[open]: the index of its
// closing parenthesis and the largest first or last value it names.
func arguments(toks []string, open int) (end, limit int, err error) {
	depth := 0
	for i := open; i < len(toks); i++ {
		switch toks[i] {
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			depth--
			if depth == 0 {
				return i, limit, nil
			}
		case "first", "last":
			if depth != 1 || i+2 >= len(toks) || toks[i+1] != ":" {
				continue
			}
			n, err := countOf(toks[i], toks[i+2])
			if err != nil {
				return 0, 0, err
			}
			limit = max(limit, n)
		}
	}
	return 0, 0, fmt.Errorf("the arguments opening at token %d never close", open)
}

// countOf is the rows argument name asks for with value: a literal count, or
// [connectionLimit] for a variable.
func countOf(name, value string) (int, error) {
	if strings.HasPrefix(value, "$") {
		return connectionLimit, nil
	}
	n, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("%s: %q is neither a variable nor a count", name, value)
	}
	return n, nil
}

// tokens splits a document into its names, variables, numbers and the
// punctuation a prediction reads, dropping strings, comments and commas.
func tokens(text string) []string {
	var out []string
	for i := 0; i < len(text); {
		c := text[i]
		switch {
		case c == '#':
			for i < len(text) && text[i] != '\n' {
				i++
			}
		case c == '"':
			i = afterString(text, i)
		case strings.HasPrefix(text[i:], "..."):
			out = append(out, "...")
			i += 3
		case strings.IndexByte("(){}[]:@", c) >= 0:
			out = append(out, string(c))
			i++
		case c == '$' || c == '-' || isNameByte(c):
			j := i + 1
			for j < len(text) && isNameByte(text[j]) {
				j++
			}
			out = append(out, text[i:j])
			i = j
		default:
			i++
		}
	}
	return out
}

// afterString is the index after the string opening at text[open], a block
// string included.
func afterString(text string, open int) int {
	if strings.HasPrefix(text[open:], `"""`) {
		if end := strings.Index(text[open+3:], `"""`); end >= 0 {
			return open + 3 + end + 3
		}
		return len(text)
	}
	for i := open + 1; i < len(text); i++ {
		switch text[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}
	return len(text)
}

func isNameByte(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

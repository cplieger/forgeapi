package gen

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v4/internal/githubwire"
	"github.com/cplieger/forgeapi/v4/internal/spec"
)

// documents is the text of every GitHub document a variant's Document names.
var documents = map[string]string{githubwire.RepoOwned.Name: githubwire.RepoOwned.Text}

// connectionLimit is the most rows GitHub lets a connection's first or last
// argument ask for, which a variable argument is predicted at
// (https://docs.github.com/en/graphql/overview/rate-limits-and-query-limits-for-the-graphql-api#node-limit).
const connectionLimit = 100

// estimates fails on the first sending variant with no estimate, and on a
// GitHub document variant whose estimate is not its document's prediction.
func estimates() error {
	for i := range spec.Table {
		e := &spec.Table[i]
		for j := range e.Variants {
			if err := estimated(&e.Variants[j]); err != nil {
				return fmt.Errorf("%s on %s: variant %q: %w", e.Method, e.Product, e.Variants[j].Name, err)
			}
		}
	}
	return nil
}

func estimated(v *spec.Variant) error {
	if v.Estimate < 1 {
		return errors.New("no estimate stated")
	}
	if v.Document == "" {
		return nil
	}
	text, ok := documents[v.Document]
	if !ok {
		return fmt.Errorf("%q is no document this package reads", v.Document)
	}
	predicted, err := predictedPoints(text)
	if err != nil {
		return fmt.Errorf("document %q: %w", v.Document, err)
	}
	if predicted != v.Estimate {
		return fmt.Errorf("estimates %d, its document predicts %d", v.Estimate, predicted)
	}
	return nil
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

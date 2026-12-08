// Package gen renders the generated parts of the root package from their
// sources: the per-product block of every Client method's godoc in client.go and
// of Open's in open.go,
// SUPPORT.md, the operation-by-product support matrix, from the expectation table
// in internal/spec; codes.go, the root's Code* constants, Codes and ErrorKind
// members, from internal/codes; and capabilities.go, each support scope's key
// list, from caps.go.
//
// TestGeneratedFilesAreCurrent owns every output: go generate runs it with
// -update to write them, and a plain run fails when one would move, which is the
// stale-output gate.
//
// A method's block is the span from the "Per forge:" line to the end of that doc
// comment, and the span is this package's alone: everything above the marker is
// written by hand and is never touched.
package gen

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v4/internal/spec"
)

const (
	clientFile  = "client.go"
	openFile    = "open.go"
	supportFile = "SUPPORT.md"

	// marker opens the generated span of a method's doc comment. It is matched
	// on a whole line, so a mention of it in prose above cannot open a span.
	marker = "// Per forge:"

	// comment is the prefix of every line of a method's doc comment, which is
	// what ends the span: the first line without it is the signature.
	comment = "//"
)

// methodFiles are the files whose doc comments carry a generated span, in the
// order they are rendered.
var methodFiles = []string{clientFile, openFile}

// signature reads a Client method's or a function's declaration line.
var signature = regexp.MustCompile(`^func (\(c \*Client\) )?(\w+)\(`)

// renderMethods replaces every operation's generated span in each of
// [methodFiles], read from files, and returns the files.
//
// It fails rather than skipping when the files and the table disagree about which
// operations exist, in either direction: an operation the table does not cover would
// publish nothing about its products, and an entry no declaration carries would be a
// row nobody reads.
func renderMethods(files map[string][]byte) (map[string][]byte, error) {
	if err := declarations(); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := make(map[string][]byte, len(methodFiles))
	for _, file := range methodFiles {
		rendered, err := renderFile(file, files[file], seen)
		if err != nil {
			return nil, err
		}
		out[file] = rendered
	}
	if err := covered(seen); err != nil {
		return nil, err
	}
	return out, nil
}

// renderFile replaces every generated span in src, the content of file, and
// marks each operation it renders in seen.
func renderFile(file string, src []byte, seen map[string]bool) ([]byte, error) {
	lines := strings.SplitAfter(string(src), "\n")
	var out strings.Builder
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSuffix(lines[i], "\n")
		if line != marker {
			out.WriteString(lines[i])
			continue
		}
		end, method, err := span(file, lines, i)
		if err != nil {
			return nil, err
		}
		rendered, err := block(method)
		if err != nil {
			return nil, err
		}
		out.WriteString(rendered)
		seen[method] = true
		i = end - 1
	}
	return []byte(out.String()), nil
}

// span finds the end of the generated span opening at lines[start] in file: the
// index of the signature line that closes it, and the operation it declares,
// "Client.<name>" for a method.
func span(file string, lines []string, start int) (end int, method string, err error) {
	end = start
	for end < len(lines) && strings.HasPrefix(lines[end], comment) {
		end++
	}
	if end >= len(lines) {
		return 0, "", fmt.Errorf("%s: a %q block at the end of the file", file, marker)
	}
	found := signature.FindStringSubmatch(lines[end])
	if found == nil {
		return 0, "", fmt.Errorf("%s: the block above %q opens no operation", file, strings.TrimSpace(lines[end]))
	}
	if found[1] != "" {
		return end, "Client." + found[2], nil
	}
	return end, found[2], nil
}

// covered fails on the first table operation no file carries a block for.
func covered(seen map[string]bool) error {
	for _, method := range methods() {
		if !seen[method] {
			return fmt.Errorf("%v: no %q block for %s", methodFiles, marker, method)
		}
	}
	return nil
}

// methods lists the table's operations once, in table order.
func methods() []string {
	var out []string
	for i := range spec.Table {
		if method := spec.Table[i].Method; !slices.Contains(out, method) {
			out = append(out, method)
		}
	}
	return out
}

// entries returns one method's four entries, in the product column order.
func entries(method string) ([]spec.Entry, error) {
	out := make([]spec.Entry, 0, len(spec.Products))
	for _, product := range spec.Products {
		entry := lookup(method, product)
		if entry == nil {
			return nil, fmt.Errorf("the table has no %s entry for %s", product, method)
		}
		out = append(out, *entry)
	}
	return out, nil
}

// lookup returns the table's entry for one method on one product, or nil when the
// table has none.
func lookup(method string, product spec.Product) *spec.Entry {
	for i := range spec.Table {
		if entry := &spec.Table[i]; entry.Method == method && entry.Product == product {
			return entry
		}
	}
	return nil
}

// block renders one method's generated span: the four exercise rows, then one
// departure list per product that has departures, products with identical lists
// folded into one heading.
func block(method string) (string, error) {
	found, err := entries(method)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	out.WriteString(marker + "\n")
	out.WriteString(comment + "\n")
	width := 0
	for _, product := range spec.Products {
		width = max(width, len(product))
	}
	for i := range found {
		fmt.Fprintf(&out, "%s\t%-*s  %s\n", comment, width, found[i].Product, exercises(&found[i]))
	}
	variants(&out, found)
	group(&out, found, departures, func(names []string) string {
		return fmt.Sprintf("%s %s %s from the normalized contract:\n", comment, join(names), verb(len(names)))
	})
	group(&out, found, sends, func(names []string) string {
		return fmt.Sprintf("%s %s %s this, where a wrong default would change the request silently:\n",
			comment, join(names), sendVerb(len(names)))
	})
	return out.String(), nil
}

// variants writes the variants a call can start on and each product's pool and
// price for them, the names [Client.PoolOf] takes, where any product sends the
// call.
func variants(out *strings.Builder, found []spec.Entry) {
	names := variantsOf(found)
	if len(names) == 0 {
		return
	}
	fmt.Fprintf(out, "%s\n%s Pools and prices, by the variant [Client.PoolOf] takes:\n%s\n", comment, comment, comment)
	for _, v := range names {
		line := v.Name + "  " + strings.Join(variantPools(found, v.Name), "; ")
		if v.Selects != "" {
			line += " (" + v.Selects + ")"
		}
		fmt.Fprintf(out, "%s\t%s\n", comment, line)
	}
}

// variantsOf is the variants of the first product that sends the operation;
// every product that does maps the same ones.
func variantsOf(found []spec.Entry) []spec.Variant {
	for i := range found {
		if len(found[i].Variants) > 0 {
			return found[i].Variants
		}
	}
	return nil
}

// variantPools is each product's pool and price for variant name, as
// "GitHub core, estimate 1, 1 point".
func variantPools(found []spec.Entry, name string) []string {
	var pools []string
	for i := range found {
		if _, row, ok := spec.Start(found[i].Product, name); ok {
			pools = append(pools, string(found[i].Product)+" "+row.Pool+priced(&row))
		}
	}
	return pools
}

// priced is a row's estimate, where its product publishes one its
// secondary-point price, and whether an anonymous connection is served.
func priced(row *spec.Row) string {
	out := fmt.Sprintf(", estimate %d", row.Estimate)
	switch {
	case row.Points == 1:
		out += ", 1 point"
	case row.Points > 1:
		out += fmt.Sprintf(", %d points", row.Points)
	}
	if row.Credential != spec.CredentialRequired {
		out += ", served anonymously"
	}
	return out
}

// group writes one section per run of products whose rows are identical, so a fact
// four products share is stated once and a fact one product has is stated where it
// belongs. A product whose rows are empty opens no section.
func group(out *strings.Builder, found []spec.Entry, rows func(*spec.Entry) string, heading func([]string) string) {
	for start := 0; start < len(found); {
		block := rows(&found[start])
		if block == "" {
			start++
			continue
		}
		end := start + 1
		for end < len(found) && rows(&found[end]) == block {
			end++
		}
		names := make([]string, 0, end-start)
		for i := start; i < end; i++ {
			names = append(names, string(found[i].Product))
		}
		out.WriteString(comment + "\n")
		out.WriteString(heading(names))
		out.WriteString(comment + "\n")
		out.WriteString(block)
		start = end
	}
}

// sends renders one product's request facts, or the empty string where this
// operation's request on that product carries no decision a consumer relies on.
//
// The part of the request each fact rides is stated beside it, because a filter a
// product takes in a query and a field another takes in a body are the same decision
// in two places, and a consumer reading only the body would miss one.
func sends(entry *spec.Entry) string {
	if len(entry.Sends) == 0 {
		return ""
	}
	field, where := 0, 0
	for _, row := range entry.Sends {
		field = max(field, len(row.Field))
		where = max(where, len(row.Where))
	}
	var out strings.Builder
	for _, row := range entry.Sends {
		fmt.Fprintf(&out, "%s\t%-*s  %-*s  %s\n", comment, field, row.Field, where, row.Where, row.Says)
	}
	return out.String()
}

func sendVerb(count int) string {
	if count == 1 {
		return "sends"
	}
	return "send"
}

// exercises is one product's row: what the call reaches there, what it costs, and
// the capability a detection can refuse it on.
//
// An entry with no route is one of two things and they read differently: a product
// that carries no such verb, where the capability refuses the call and a departure
// row of that entry says what is absent, and a route nothing has settled yet,
// where the row says that rather than naming a plausible one.
func exercises(entry *spec.Entry) string {
	switch {
	case entry.Exercises != "":
		return entry.Exercises + ", " + price(entry.Requests) + needs(entry)
	case entry.Support == spec.Unsupported:
		return "no route: this product carries no such verb, so the call is refused" + needs(entry)
	default:
		return "no route settled yet, so no price" + needs(entry)
	}
}

// price states a call's requests. A range reads as one, because the arms are a
// degradation path or a fold's pages rather than an estimate, and a paged figure
// says so, because what a whole list costs is that figure times the pages taken.
func price(requests spec.Requests) string {
	named := perName(requests)
	if requests.Max == 0 && named != "" {
		if strings.HasSuffix(named, "one") {
			return named + " request per " + requests.Named
		}
		return named + " requests per " + requests.Named
	}
	var out string
	switch {
	case requests.Max == 0:
		out = "no request"
	case requests.Min != requests.Max && requests.Max == 1:
		out = fmt.Sprintf("%d to 1 request", requests.Min)
	case requests.Min != requests.Max:
		out = fmt.Sprintf("%d to %d requests", requests.Min, requests.Max)
	case requests.Min == 1:
		out = "1 request"
	default:
		out = fmt.Sprintf("%d requests", requests.Min)
	}
	if requests.Paged {
		out += " per page"
	}
	switch {
	case requests.PerItem == 1:
		out += " plus one per row"
	case requests.PerItem > 1:
		out += fmt.Sprintf(" plus %d per row", requests.PerItem)
	}
	switch {
	case requests.PerItemCeiling == 1:
		out += " plus up to one per row"
	case requests.PerItemCeiling > 1:
		out += fmt.Sprintf(" plus up to %d per row", requests.PerItemCeiling)
	}
	if named != "" {
		out += " plus " + named + " per " + requests.Named
	}
	return out
}

// perName is how many requests each label name the call names adds, empty where
// a name adds none: a fixed count, a range, or a ceiling alone.
func perName(requests spec.Requests) string {
	most := requests.PerName + requests.PerNameCeiling
	switch {
	case most == 0:
		return ""
	case requests.PerNameCeiling == 0:
		return count(requests.PerName)
	case requests.PerName == 0:
		return "up to " + count(most)
	}
	return count(requests.PerName) + " to " + count(most)
}

// count spells a per-name figure as the other per-row figures are spelled.
func count(n int) string {
	if n == 1 {
		return "one"
	}
	return strconv.Itoa(n)
}

func needs(entry *spec.Entry) string {
	if entry.Needs == "" {
		return ""
	}
	return "; needs " + entry.Needs
}

// departures renders one product's departure rows, or the empty string where the
// product delivers every field as the contract states it.
//
// Runs of fields that depart for the SAME stated reason fold into one row, and a
// reason covering every field the operation publishes reads as that, which is
// what keeps a wholly unmeasured column to one line instead of two dozen.
func departures(entry *spec.Entry) string {
	if len(entry.Departures) == 0 {
		return ""
	}
	type group struct {
		kind   spec.Kind
		says   string
		fields []string
	}
	var groups []group
	for _, row := range entry.Departures {
		if last := len(groups) - 1; last >= 0 && groups[last].kind == row.Kind && groups[last].says == row.Says {
			groups[last].fields = append(groups[last].fields, row.Field)
			continue
		}
		groups = append(groups, group{kind: row.Kind, says: row.Says, fields: []string{row.Field}})
	}
	subjects := make([]string, len(groups))
	for i, g := range groups {
		subjects[i] = list(g.fields)
	}
	if len(groups) == 1 && len(groups[0].fields) > 1 && len(groups[0].fields) == spec.Fields[entry.Method] {
		subjects[0] = "every field"
	}
	subject, kind := 0, 0
	for i, g := range groups {
		subject = max(subject, len(subjects[i]))
		kind = max(kind, len(g.kind))
	}
	var out strings.Builder
	for i, g := range groups {
		fmt.Fprintf(&out, "%s\t%-*s  %-*s  %s\n", comment, subject, subjects[i], kind, g.kind, g.says)
	}
	return out.String()
}

// listed bounds how many field names one departure row spells out. A column
// nobody has measured departs on two dozen fields for one reason, and spelling
// them all puts a 500-character line in a doc comment for no reader's benefit.
const listed = 4

// list names a group's fields, the first few and a count of the rest.
func list(fields []string) string {
	if len(fields) <= listed {
		return strings.Join(fields, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(fields[:listed], ", "), len(fields)-listed)
}

func join(names []string) string {
	switch len(names) {
	case 1:
		return names[0]
	case 2:
		return names[0] + " and " + names[1]
	default:
		return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
	}
}

func verb(count int) string {
	if count == 1 {
		return "departs"
	}
	return "depart"
}

// renderSupport writes the matrix a reader opens first: one row per operation,
// one column per product, each cell a support status.
func renderSupport() []byte {
	var out strings.Builder
	out.WriteString("# Support matrix\n\n")
	out.WriteString("<!-- Generated from internal/spec by internal/gen. Edit the table, then run go generate ./... -->\n\n")
	out.WriteString("This table has one row per operation and one column per forge product. ")
	out.WriteString("Each operation returns the same types on every product, and what those types promise is the normalized contract.\n\n")
	out.WriteString("`pending` says the library claims no support on that product yet. ")
	out.WriteString("Either no family implements the operation there, or the measured instance answered it in a way the normalized contract does not cover. ")
	out.WriteString("In that second case, the operation's godoc states the difference field by field.\n\n")
	out.WriteString("`unsupported` says the product has no such operation, and no implementation can change that.\n\n")
	out.WriteString("Where a product departs from the normalized contract, the operation's own godoc on [pkg.go.dev](https://pkg.go.dev/github.com/cplieger/forgeapi/v4) lists each departure, so this table holds only the status.\n\n")
	out.WriteString("| Operation |")
	for _, product := range spec.Products {
		out.WriteString(" " + string(product) + " |")
	}
	// One space of padding on every cell, separator row included: the Markdown
	// linter's compact table style requires it, and a separator written without it
	// fails the published file's own lint.
	out.WriteString("\n| --- |")
	for range spec.Products {
		out.WriteString(" --- |")
	}
	out.WriteString("\n")
	for _, method := range methods() {
		out.WriteString("| `" + method + "` |")
		for _, product := range spec.Products {
			cell := ""
			for i := range spec.Table {
				if entry := &spec.Table[i]; entry.Method == method && entry.Product == product {
					cell = string(entry.Support)
				}
			}
			out.WriteString(" " + cell + " |")
		}
		out.WriteString("\n")
	}
	renderPools(&out)
	renderPacing(&out)
	renderThrottles(&out)
	renderFigures(&out)
	renderRevalidations(&out)
	return []byte(out.String())
}

// renderPools writes the pool every variant of every operation is charged to
// on each product, which [Client.PoolOf] answers before any answer.
func renderPools(out *strings.Builder) {
	out.WriteString("\n## Rate-limit pools\n\n")
	out.WriteString("Every exchange is charged from its first send to the pool its row names for the product, which `Attempt.Pool` carries and `Client.PoolOf` answers before any answer. ")
	out.WriteString("An operation whose inputs choose between first exchanges has one variant per alternative, named as `Attempt.Variant` and `PoolOf` name it. ")
	out.WriteString("Each cell is the variant's first row; an answer naming another of the product's known pools moves that row onto it until an answer names the row's own again. ")
	out.WriteString("Each cell also states the estimate, the units one exchange reserves in its pool before it is sent (`Attempt.Estimate`: 1 for a request, a GitHub document's predicted points), ")
	out.WriteString("and on GitHub the secondary points GitHub publishes for the exchange's kind of request (`Attempt.Points`), an estimate on GitHub's own terms. ")
	out.WriteString("A cell marked served anonymously is one an `Anonymous` connection may call; on such a connection every other answers `CodeAnonymousRefused` before any request.\n\n")
	out.WriteString("| Variant | Selected by |")
	for _, product := range spec.Products {
		out.WriteString(" " + string(product) + " |")
	}
	out.WriteString("\n| --- | --- |")
	for range spec.Products {
		out.WriteString(" --- |")
	}
	out.WriteString("\n")
	for _, method := range methods() {
		found, err := entries(method)
		if err != nil {
			continue
		}
		for _, v := range variantsOf(found) {
			fmt.Fprintf(out, "| `%s` | %s |", v.Name, cmp.Or(v.Selects, "every call"))
			for i := range found {
				cell := "sends nothing"
				if _, row, ok := spec.Start(found[i].Product, v.Name); ok {
					cell = "`" + row.Pool + "`" + priced(&row)
				}
				fmt.Fprintf(out, " %s |", cell)
			}
			out.WriteString("\n")
		}
	}
}

// renderPacing writes the secondary limits each product publishes, which
// ConnectionCaps.Pacing carries and Support(CapPacing) answers the standing of.
func renderPacing(out *strings.Builder) {
	out.WriteString("\n## Published pacing\n\n")
	out.WriteString("`ConnectionCaps.Pacing` carries the secondary limits a product publishes, and `Support(CapPacing)` answers their standing: ")
	out.WriteString("`yes` where they are published, `unknown` where the instance's administrator sets them, `no` where the product publishes none. ")
	out.WriteString("Set a cap only from figures answered `yes`, and elsewhere pace from the holds and the answers' figures.\n\n")
	out.WriteString("| Product | Instances | Standing | Evidence |\n| --- | --- | --- | --- |\n")
	for _, product := range spec.Products {
		for i := range spec.Pacings {
			if p := &spec.Pacings[i]; p.Product == product {
				fmt.Fprintf(out, "| %s | %s | %s | %s |\n", product, instances(p), p.Standing, p.Says)
			}
		}
	}
}

// instances is the Instances cell of one pacing row.
func instances(p *spec.Pacing) string {
	if p.Instance != "" {
		return "`" + p.Instance + "`"
	}
	for i := range spec.Pacings {
		if spec.Pacings[i].Product == p.Product && spec.Pacings[i].Instance != "" {
			return "every other"
		}
	}
	return "every"
}

// renderFigures writes where each product's answers carry the rate-limit
// figures a failed answer's Error and the client's budget report.
func renderFigures(out *strings.Builder) {
	out.WriteString("\n## Rate-limit figures\n\n")
	out.WriteString("A failed answer's `Error` carries the figures its answer states: `Pool`, `Remaining`, `Reset` and `Secondary`. ")
	out.WriteString("Where the answer states none, `Pool` is empty (on the Gitea family a stated figure names `service`, the whole service), `Remaining` reads `BudgetRemainingUnknown` and `Reset` is the zero time. ")
	out.WriteString("`BudgetState().Pools` and each client's `PoolOf` read the pool and its figures from every answer.\n\n")
	out.WriteString("| Product | Figure | Header | Answer |\n| --- | --- | --- | --- |\n")
	for _, product := range spec.Products {
		for _, field := range spec.FigureFields {
			for _, f := range spec.Figures {
				if f.Product == product && f.Field == field {
					fmt.Fprintf(out, "| %s | `%s` | %s | %s |\n", product, field, figureSource(&f), f.Says)
				}
			}
		}
	}
}

// figureSource is the Header cell of one figure's row.
func figureSource(f *spec.Figure) string {
	header := "none"
	switch {
	case f.Param != "":
		header = "`" + f.Header + "`, its `" + f.Param + "` parameter"
	case f.Header != "":
		header = "`" + f.Header + "`"
	}
	if f.Message != "" {
		header += ", or a message carrying \"" + f.Message + "\""
	}
	return header
}

// renderRevalidations writes what each product does with a conditional read, which
// is what the read cache and the published prices follow.
func renderRevalidations(out *strings.Builder) {
	out.WriteString("\n## Conditional reads\n\n")
	out.WriteString("The read cache revalidates a REST read whose earlier answer it holds, outside the reads [the read cache](docs/read-cache.md#what-is-never-cached) leaves out, and serves that answer only where the instance answers `304 Not Modified`. ")
	out.WriteString("A product that sends no validator is never revalidated. The price is what one not-modified answer bills.\n\n")
	out.WriteString("| Product | Validators | Price of a 304 | Documents | Answer |\n| --- | --- | --- | --- | --- |\n")
	for _, product := range spec.Products {
		for _, r := range spec.Revalidations {
			if r.Product == product {
				fmt.Fprintf(out, "| %s | %s | %d | %s | %s |\n", product, r.Validators, r.NotModifiedPrice, r.Documents, r.Says)
			}
		}
	}
}

// renderThrottles writes the answers each product sends for its rate limit, which
// every operation reports as KindRateLimited rather than the status's own kind.
func renderThrottles(out *strings.Builder) {
	out.WriteString("\n## Rate-limit answers\n\n")
	out.WriteString("Every operation reports these answers as `KindRateLimited`, with `RetryAfter` set from the `Retry-After` header where the answer carries one.\n\n")

	out.WriteString("| Product | Status | Header | Answer |\n| --- | --- | --- | --- |\n")
	for _, product := range spec.Products {
		for _, th := range spec.Throttles {
			if th.Product != product {
				continue
			}
			header := "none: the status alone"
			switch {
			case th.Message != "" && th.Header != "":
				header = "`" + th.Header + ": " + th.Value + "` and a message carrying \"" + th.Message + "\""
			case th.Message != "":
				header = "none: a message carrying \"" + th.Message + "\""
			case th.Header != "" && th.Value != "":
				header = "`" + th.Header + ": " + th.Value + "`"
			case th.Header != "":
				header = "`" + th.Header + "`, any value"
			}
			status := strconv.Itoa(th.Status)
			if th.Document {
				status += ", a document's errors and no data"
			}
			fmt.Fprintf(out, "| %s | %s | %s | %s |\n", product, status, header, th.Says)
		}
	}
}

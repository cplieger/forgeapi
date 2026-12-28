package transport

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

// pageSeparator divides the fields of a continuation. No decimal and no character
// of the base64url alphabet is it.
const pageSeparator = "."

// callDigestBytes is how much of a call's hash its continuations carry: enough that
// two calls one caller makes never share it, and short enough that a continuation
// stays far inside the cursor's byte cap whatever the repository's, the owner's or
// the connection's length.
const callDigestBytes = 12

// PageCall mints and reads the continuations of one call.
type PageCall struct {
	conn   *Conn
	op     string
	digest string
	bound  int
}

// CallName names the call a continuation belongs to: Scope is the caller's
// encoding of what the call addresses, the same on every page of the call, and
// Ref and Path a repository read's arguments, empty on other calls.
type CallName struct {
	Op, Scope, Ref, Path string
}

// PageCall binds continuations to this connection and the named call.
func (c *Conn) PageCall(name CallName, set *ListSettings) PageCall {
	p := newPageCall(c.family, connectionOf(c.apiBase), name, set)
	p.conn, p.op = c, name.Op
	return p
}

// connectionOf is the API base a continuation names: the scheme and the host
// lowercased, the scheme's default port dropped, and the path as the one path
// comparison reads it with a trailing slash trimmed ([instanceOf]). The path
// stays, since two instances one host serves under two relative roots are two
// connections.
func connectionOf(base *url.URL) string { return instanceOf(base) }

// originPart is base's scheme lowercased and its host folded ([foldHost]),
// with its port where it is not the scheme's default.
func originPart(base *url.URL) string {
	scheme := FoldASCII(base.Scheme)
	host := foldHost(base.Hostname())
	if port := base.Port(); port != "" && port != defaultPort(scheme) {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return scheme + "://" + host
}

// filterOf spells set's filters that take no text of their own.
func filterOf(set *ListSettings) string {
	filter := ""
	if set.Visibility != visibilityAny {
		filter = "visibility:" + strconv.Itoa(int(set.Visibility))
	}
	if set.RunStateSet {
		filter += "run_state:" + strconv.Itoa(int(set.RunState))
	}
	if set.StateSet {
		filter += "state:" + strconv.Itoa(int(set.State))
	}
	if set.ReviewRequested {
		filter += "review_requested"
	}
	if set.Assigned {
		filter += "assigned"
	}
	if set.SinceSet {
		filter += "since:" + strconv.FormatInt(set.Since.Unix(), 10)
	}
	if set.UpdatedSinceSet {
		filter += "updated_since:" + strconv.FormatInt(set.UpdatedSince.Unix(), 10)
	}
	return filter
}

// newPageCall hashes the call's fields, each length-prefixed and the labels
// counted, so no two calls share an encoding.
func newPageCall(family Product, connection string, name CallName, set *ListSettings) PageCall {
	whose := "author"
	if set.OwnerSet {
		whose = "owner:" + FoldASCII(set.Owner)
	}
	fields := []string{family.String(), connection, name.Op, name.Scope, whose, filterOf(set)}
	if set.LabelsSet {
		fields = append(fields, "labels", strconv.Itoa(len(set.Labels)))
		fields = append(fields, slices.Sorted(slices.Values(set.Labels))...)
	}
	if set.TagPrefixSet {
		fields = append(fields, "tag_prefix", set.TagPrefix)
	}
	if set.PathSet {
		fields = append(fields, "path", set.Path)
	}
	if set.BranchSet {
		fields = append(fields, "branch", set.Branch)
	}
	if set.WorkflowSet {
		fields = append(fields, "workflow", set.Workflow)
	}
	if name.Ref != "" || name.Path != "" {
		fields = append(fields, "at", name.Ref, name.Path)
	}
	var named []byte
	for _, field := range fields {
		named = strconv.AppendInt(named, int64(len(field)), 10)
		named = append(named, ':')
		named = append(named, field...)
	}
	sum := sha256.Sum256(named)
	return PageCall{
		digest: base64.RawURLEncoding.EncodeToString(sum[:callDigestBytes]),
		bound:  set.PageBound,
	}
}

// Mint is the page-numbered continuation resuming this call at position: prefix,
// then the position's numbers in order, the page bound and the call's digest,
// separated.
func (p PageCall) Mint(prefix string, position ...int) Cursor {
	wide := make([]int64, len(position))
	for i, n := range position {
		wide[i] = int64(n)
	}
	return p.MintWide(prefix, wide...)
}

// MintWide is [PageCall.Mint] over 64-bit numbers, for a position naming a value an
// int may not hold, such as a run id.
func (p PageCall) MintWide(prefix string, position ...int64) Cursor {
	c := []byte(prefix)
	for _, n := range position {
		c = strconv.AppendInt(c, n, 10)
		c = append(c, pageSeparator...)
	}
	c = strconv.AppendInt(c, int64(p.bound), 10)
	c = append(c, pageSeparator...)
	c = append(c, p.digest...)
	return Cursor(c)
}

// MaxPosition is the largest number [PageCall.Resume] reads, far above any
// position a forge serves, so that the next position a walk mints from it
// cannot overflow.
const MaxPosition = 1 << 30

// Resume reads the count numbers of a [PageCall.Mint] continuation's position
// under prefix, refusing [codes.CursorInvalid] another encoding, another call's
// digest, a page bound other than the call's and a number past
// [MaxPosition]; each number's lower bound is the family's to check.
func (p PageCall) Resume(c Cursor, prefix string, count int) ([]int, error) {
	fields, err := p.positionFields(c, prefix, count)
	if err != nil {
		return nil, err
	}
	return numbers(fields)
}

func numbers(fields []string) ([]int, error) {
	position := make([]int, len(fields))
	for i, field := range fields {
		n, err := strconv.Atoi(field)
		switch {
		case err != nil:
			return nil, Local(codes.CursorInvalid, "continuation is not in this list's encoding")
		case n > MaxPosition:
			return nil, Local(codes.CursorInvalid, "continuation names a position past any a walk reaches")
		}
		position[i] = n
	}
	return position, nil
}

// ResumeWide is [PageCall.Resume] over 64-bit numbers, reading what
// [PageCall.MintWide] minted.
func (p PageCall) ResumeWide(c Cursor, prefix string, count int) ([]int64, error) {
	fields, err := p.positionFields(c, prefix, count)
	if err != nil {
		return nil, err
	}
	position := make([]int64, count)
	for i := range count {
		n, err := strconv.ParseInt(fields[i], 10, 64)
		if err != nil {
			return nil, Local(codes.CursorInvalid, "continuation is not in this list's encoding")
		}
		position[i] = n
	}
	return position, nil
}

// Pin is the snapshot a pinned continuation resumes inside, such as a commit or
// tree id: nonempty, and free of the separator.
type Pin string

// MintPinned is [PageCall.Mint] binding the continuation to pin.
func (p PageCall) MintPinned(prefix string, pin Pin, position ...int) Cursor {
	return p.Mint(prefix+pageSeparator+string(pin)+pageSeparator, position...)
}

// ResumePinned reads the pin and the count numbers [PageCall.MintPinned] minted
// under prefix, refused as [PageCall.Resume] refuses and where the pin is empty;
// the pin's form and each number's lower bound are the family's to check.
func (p PageCall) ResumePinned(c Cursor, prefix string, count int) (pin Pin, position []int, err error) {
	fields, err := p.positionFields(c, prefix+pageSeparator, 1+count)
	if err != nil {
		return "", nil, err
	}
	if fields[0] == "" {
		return "", nil, Local(codes.CursorInvalid, "continuation is not in this list's encoding")
	}
	if position, err = numbers(fields[1:]); err != nil {
		return "", nil, err
	}
	return Pin(fields[0]), position, nil
}

// positionFields is the count position fields of a page-numbered continuation this
// call minted under prefix. Changing the bound can change which rows a page
// number addresses.
func (p PageCall) positionFields(c Cursor, prefix string, count int) ([]string, error) {
	fields, err := p.fields(c, prefix, count+1)
	if err != nil {
		return nil, err
	}
	bound, err := strconv.Atoi(fields[count])
	if err != nil || bound < 1 {
		return nil, Local(codes.CursorInvalid, "continuation names no page bound")
	}
	if bound != p.bound {
		return nil, Local(codes.CursorInvalid, "continuation records a page bound of "+strconv.Itoa(bound)+
			" and this call's is "+strconv.Itoa(p.bound)+"; the walk resumes at its recorded bound alone, so a walk at another bound starts again from the first page")
	}
	return fields[:count], nil
}

// MintPosition is the continuation resuming this call at an upstream connection's own
// position: prefix, then the position's fields in order and the call's digest,
// separated. Each field is the family's own encoding and carries no separator. It
// carries no page bound, since a connection position resumes at the row after the
// last one served whatever page size the next call asks.
func (p PageCall) MintPosition(prefix string, position ...string) Cursor {
	c := []byte(prefix)
	for _, field := range position {
		c = append(c, field...)
		c = append(c, pageSeparator...)
	}
	c = append(c, p.digest...)
	return Cursor(c)
}

// UpstreamPosition is a position that ends in a forge's own token: Prefix
// and Fields as [PageCall.MintPosition] takes them, and Token as the forge
// spelt it.
type UpstreamPosition struct {
	Prefix string
	Token  string
	Fields []string
}

// MintUpstream is [PageCall.MintPosition] for at, the position the answer to
// exchange ex named. It carries the token base64url, which keeps the encoded
// token free of the field separator. A token whose continuation
// exceeds [MaxCursorBytes] is refused [codes.AnswerMismatch] with
// [codes.KindUpstream] on that answer.
func (p PageCall) MintUpstream(ctx context.Context, ex Exchange, answer *Response, at UpstreamPosition) (Cursor, error) {
	c := p.MintPosition(at.Prefix, append(slices.Clip(at.Fields), base64.RawURLEncoding.EncodeToString([]byte(at.Token)))...)
	if len(c) > MaxCursorBytes {
		return "", p.conn.FailQuoted(ctx, p.op, ex, answer, codes.AnswerMismatch, codes.KindUpstream,
			own("the forge named a next-page position longer than a continuation can carry"))
	}
	return c, nil
}

// ResumePosition reads the count fields of a [PageCall.MintPosition] continuation's
// position under prefix, refusing another encoding and another call's digest with
// [codes.CursorInvalid]; each field's form is the caller's to check.
func (p PageCall) ResumePosition(c Cursor, prefix string, count int) ([]string, error) {
	return p.fields(c, prefix, count)
}

// fields splits a continuation minted under prefix into the count fields before its
// digest, refusing one of another shape or whose digest names another call.
func (p PageCall) fields(c Cursor, prefix string, count int) ([]string, error) {
	rest, ok := strings.CutPrefix(string(c), prefix)
	fields := strings.Split(rest, pageSeparator)
	if !ok || len(fields) != count+1 {
		return nil, Local(codes.CursorInvalid, "continuation is not in this list's encoding")
	}
	if fields[count] != p.digest {
		return nil, Local(codes.CursorInvalid,
			"continuation's call digest does not match this call's digest")
	}
	return fields[:count], nil
}

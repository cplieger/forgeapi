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

// PageCall is one list call held for its continuations: the digest of what
// [Conn.PageCall] folds, the call's page bound, which only the page-numbered
// encodings record, and the connection and operation [PageCall.MintUpstream]
// refuses on.
type PageCall struct {
	conn   *Conn
	op     string
	digest string
	bound  int
}

// PageCall names the call one list operation is making on this connection. op is
// the operation as its client method spells it; repo is the derived identifier the
// caller encoded for the repository the call addresses, the zero reference's on a
// list no repository addresses; set's owner scope, visibility and filters fold
// beside them; at is what else the call names, in order, such as a repository
// read's ref and path, each byte for byte. An owner folds as repo's encoding folds
// it, and the API base as [connectionOf] states, so two spellings name one call.
func (c *Conn) PageCall(op, repo string, set *ListSettings, at ...string) PageCall {
	p := newPageCall(c.family, connectionOf(c.apiBase), op, repo, set, at...)
	p.conn, p.op = c, op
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

// newPageCall hashes the call's fields, each length-prefixed and the labels
// counted, so no two calls share an encoding.
func newPageCall(family Product, connection, op, repo string, set *ListSettings, at ...string) PageCall {
	scope := "author"
	if set.OwnerSet {
		scope = "owner:" + FoldASCII(set.Owner)
	}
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
	if set.SinceSet {
		filter += "since:" + strconv.FormatInt(set.Since.Unix(), 10)
	}
	fields := []string{family.String(), connection, op, repo, scope, filter}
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
	if len(at) > 0 {
		fields = append(append(fields, "at"), at...)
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

// Resume reads the count numbers of a continuation's position under prefix,
// refusing what [BoundRefused] and [PageCall.ResumePosition] refuse; each
// number's range is the family's to check.
func (p PageCall) Resume(c Cursor, prefix string, count int) ([]int, error) {
	fields, err := p.positionFields(c, prefix, count)
	if err != nil {
		return nil, err
	}
	position := make([]int, count)
	for i := range count {
		n, err := strconv.Atoi(fields[i])
		if err != nil {
			return nil, Local(codes.CursorInvalid, "continuation is not in this list's encoding")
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

// MintPinned is [PageCall.Mint] inside the snapshot pin names, such as a pinned
// commit or tree id, which carries no separator: prefix and pin, then Mint's fields.
func (p PageCall) MintPinned(prefix, pin string, position ...int) Cursor {
	return p.Mint(prefix+pin+pageSeparator, position...)
}

// ResumePinned reads the pin and the count numbers [PageCall.MintPinned] minted
// under prefix, refused as [PageCall.Resume] refuses; the pin's form and each
// number's range are the family's to check.
func (p PageCall) ResumePinned(c Cursor, prefix string, count int) (pin string, position []int, err error) {
	rest, ok := strings.CutPrefix(string(c), prefix)
	pin, rest, cut := strings.Cut(rest, pageSeparator)
	if !ok || !cut || pin == "" {
		return "", nil, Local(codes.CursorInvalid, "continuation is not in this list's encoding")
	}
	if position, err = p.Resume(Cursor(rest), "", count); err != nil {
		return "", nil, err
	}
	return pin, position, nil
}

// positionFields is the count position fields of a page-numbered continuation this
// call minted under prefix, once its page bound is the call's own.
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
		return nil, BoundRefused(bound, p.bound)
	}
	return fields[:count], nil
}

// BoundRefused is the [codes.CursorInvalid] refusal of a continuation recording
// page bound recorded where the call's is bound: a walk that records its bound
// resumes at it alone.
func BoundRefused(recorded, bound int) *Failure {
	return Local(codes.CursorInvalid, "continuation records a page bound of "+strconv.Itoa(recorded)+
		" and this call's is "+strconv.Itoa(bound)+"; the walk resumes at its recorded bound alone, so a walk at another bound starts again from the first page")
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

// MintUpstream is [PageCall.MintPosition] for a position ending in a forge's
// own token, which answer, the answer to exchange ex, named: fields, then the
// token base64url, since its spelling is the forge's. A token whose
// continuation would pass [MaxCursorBytes] is refused [codes.AnswerMismatch]
// with [codes.KindUpstream] on that answer.
func (p PageCall) MintUpstream(ctx context.Context, ex Exchange, answer *Response, prefix, token string, fields ...string) (Cursor, error) {
	c := p.MintPosition(prefix, append(slices.Clip(fields), base64.RawURLEncoding.EncodeToString([]byte(token)))...)
	if len(c) > MaxCursorBytes {
		return "", p.conn.FailQuoted(ctx, p.op, ex, answer, codes.AnswerMismatch, codes.KindUpstream,
			own("the forge named a next-page position longer than a continuation can carry"))
	}
	return c, nil
}

// ResumePosition reads the count fields of a [PageCall.MintPosition] continuation's
// position under prefix, refusing another encoding and another call's digest with
// [codes.CursorInvalid]; each field's form, and any bound a field records, is the
// family's to check.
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

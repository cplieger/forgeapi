package forgeapi

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// The continuation prefixes of an App user token's owner walk, one per list
// it reads in turn: the account's organizations, then its installations.
const (
	githubOrgsCursorPrefix     = "a"
	githubInstallsCursorPrefix = "i"
)

// githubDigestWords is how many 32-bit position numbers a SHA-256 digest
// rides a continuation as.
const githubDigestWords = sha256.Size / 4

// listOwners reads by the token's kind, which the token's prefix names
// ([githubTokenKind]): GET /user/orgs answers a fine-grained token an empty
// list, and an App user token reaches the owners its App is installed on.
// A continuation is read by the walk its prefix names before any request,
// and refused once the pin is read where the token's kind reads the other.
func (c *githubClient) listOwners(ctx context.Context, opts ...ListOption) (Page[Owner], error) {
	const op = "ListOwners"
	ctx = call(ctx, c.core, op, op)
	set, err := ownerListing(opts)
	if err != nil {
		return Page[Owner]{}, err
	}
	call := c.core.PageCall(op, RepoRef{}.Encode(), &set)
	after := Cursor(set.After)
	appWalk := strings.HasPrefix(string(after), githubOrgsCursorPrefix) || strings.HasPrefix(string(after), githubInstallsCursorPrefix)
	member, walk := githubRestWalk{call: call, page: 1}, githubOwnerWalk{call: call, page: 1}
	if appWalk {
		walk, err = githubOwnerWalkAt(call, after)
	} else {
		member, err = githubRestWalkAt(call, after)
	}
	if err != nil {
		return Page[Owner]{}, err
	}
	if bounded, ok := c.unpagedList[Owner](after); ok {
		return bounded, nil
	}
	if err := c.ensurePin(ctx, op); err != nil {
		return Page[Owner]{}, err
	}
	kind := tokenKindOf(c.credential, githubTokenKind)
	switch {
	case kind == TokenFineGrained:
		return c.scopedOwners(ctx, op, &set)
	case after != "" && appWalk != (kind == TokenAppUser):
		return Page[Owner]{}, transport.Local(CodeCursorInvalid, "continuation records the owner walk of another kind of token than this connection's")
	case kind == TokenAppUser:
		return c.appUserOwners(ctx, op, &walk, &set)
	}
	return c.memberOwners(ctx, op, member, &set)
}

// scopedOwners is a fine-grained token's one page: its own namespace, since
// the token reaches one owner and states none of the account's others.
func (c *githubClient) scopedOwners(ctx context.Context, op string, set *transport.ListSettings) (Page[Owner], error) {
	if set.After != "" {
		return Page[Owner]{}, transport.Local(CodeCursorInvalid, "a fine-grained token's owner list is one page, so no continuation names a position in it")
	}
	own, err := c.ownNamespace(ctx, op)
	if err != nil {
		return Page[Owner]{}, err
	}
	p := c.partial(PartialTokenScoped, 1)
	p.OmittedAtLeast = 0
	return Page[Owner]{Items: []Owner{own}, Partial: p}, nil
}

// memberOwners is a classic or OAuth token's walk over GET /user/orgs.
func (c *githubClient) memberOwners(ctx context.Context, op string, walk githubRestWalk, set *transport.ListSettings) (Page[Owner], error) {
	walk.size = min(ownersPerPage(set.PageBound), githubRestPerPageMax)
	items := make([]Owner, 0, 1+walk.size)
	if set.After == "" {
		own, err := c.ownNamespace(ctx, op)
		if err != nil {
			return Page[Owner]{}, err
		}
		items = append(items, own)
		if set.PageBound == 1 {
			return Page[Owner]{Items: items, Next: walk.here()}, nil
		}
	}
	orgs, resp, err := c.orgPage(ctx, op, walk.page, ownersPerPage(set.PageBound))
	if err != nil {
		return ownersAfterFailure(items, walk.here(), err, c.partial)
	}
	items = append(items, orgs...)
	next, err := walk.nextAfter(ctx, c.core, op, resp, len(orgs))
	if err != nil {
		return Page[Owner]{}, err
	}
	return Page[Owner]{Items: items, Next: next, Partial: c.listPartial(resp, len(items), next, walk.page)}, nil
}

// githubOwnerWalk is where an App user token's owner walk stands: the list
// and its page, the own namespace's id, which the second list drops, and
// the running digest of the organization ids the first list answered, in
// order.
type githubOwnerWalk struct {
	call     transport.PageCall
	page     int
	own      int64
	digest   [sha256.Size]byte
	installs bool
}

// githubOwnerWalkAt reads where an App user token's owner walk stands from
// its continuation, the empty one being the first page.
func githubOwnerWalkAt(call transport.PageCall, c Cursor) (githubOwnerWalk, error) {
	if c == "" {
		return githubOwnerWalk{call: call, page: 1}, nil
	}
	if err := ValidateCursor(c); err != nil {
		return githubOwnerWalk{}, err
	}
	w := githubOwnerWalk{call: call}
	prefix := githubOrgsCursorPrefix
	if strings.HasPrefix(string(c), githubInstallsCursorPrefix) {
		prefix, w.installs = githubInstallsCursorPrefix, true
	}
	position, err := call.ResumeWide(transport.Cursor(c), prefix, 2+githubDigestWords)
	if err != nil {
		return githubOwnerWalk{}, err
	}
	page := position[0]
	if page < 1 || page > math.MaxInt32 || position[1] < 1 {
		return githubOwnerWalk{}, transport.Local(CodeCursorInvalid, "continuation names no page and no own namespace")
	}
	w.page, w.own = int(page), position[1]
	for i, n := range position[2:] {
		if n < 0 || n > math.MaxUint32 {
			return githubOwnerWalk{}, transport.Local(CodeCursorInvalid, "continuation names no digest")
		}
		binary.BigEndian.PutUint32(w.digest[i*4:], uint32(n))
	}
	return w, nil
}

// mint is the continuation naming the page w stands at.
func (w *githubOwnerWalk) mint() Cursor {
	prefix := githubOrgsCursorPrefix
	if w.installs {
		prefix = githubInstallsCursorPrefix
	}
	position := make([]int64, 0, 2+githubDigestWords)
	position = append(position, int64(w.page), w.own)
	for i := range githubDigestWords {
		position = append(position, int64(binary.BigEndian.Uint32(w.digest[i*4:])))
	}
	return Cursor(w.call.MintWide(prefix, position...))
}

// githubChain is digest d extended by one organization id, so the digest
// covers the ids in the order answered whatever pages answered them.
func githubChain(d [sha256.Size]byte, id int64) [sha256.Size]byte {
	return sha256.Sum256(strconv.AppendInt(d[:], id, 10))
}

// appUserOwners is an App user token's walk: every page of GET /user/orgs,
// then every page of GET /user/installations, each of which reads the
// organizations again to their end and drops the owners they or the own
// namespace answered. A re-read whose ids hash otherwise than the first
// list's is a membership changed between the lists. The token reaches only
// the accounts its App is installed on, so the last page is token-scoped.
func (c *githubClient) appUserOwners(ctx context.Context, op string, w *githubOwnerWalk, set *transport.ListSettings) (Page[Owner], error) {
	if w.installs {
		return c.installedOwners(ctx, op, w, set)
	}
	size := ownersPerPage(set.PageBound)
	items := make([]Owner, 0, 1+min(size, githubRestPerPageMax))
	if set.After == "" {
		own, err := c.ownNamespace(ctx, op)
		if err != nil {
			return Page[Owner]{}, err
		}
		items, w.own = append(items, own), own.ForgeID
		if set.PageBound == 1 {
			return Page[Owner]{Items: items, Next: w.mint()}, nil
		}
	}
	orgs, resp, err := c.orgPage(ctx, op, w.page, size)
	if err != nil {
		return ownersAfterFailure(items, w.mint(), err, c.partial)
	}
	page := w.page
	for i := range orgs {
		w.digest = githubChain(w.digest, orgs[i].ForgeID)
	}
	items = append(items, orgs...)
	more, err := githubMore(ctx, c.core, op, resp, len(orgs) >= min(size, githubRestPerPageMax))
	if err != nil {
		return Page[Owner]{}, err
	}
	w.page++
	if !more {
		w.page, w.installs = 1, true
	}
	next := w.mint()
	return Page[Owner]{Items: items, Next: next, Partial: c.listPartial(resp, len(items), next, page)}, nil
}

// installedOwners is one page of an App user token's second list.
func (c *githubClient) installedOwners(ctx context.Context, op string, w *githubOwnerWalk, set *transport.ListSettings) (Page[Owner], error) {
	size := ownersPerPage(set.PageBound)
	var page githubwire.RestInstallations
	resp, err := c.readJSON(ctx, op, "GET /user/installations", "/user/installations", githubOwnersQuery(w.page, size), &page)
	if err != nil {
		return Page[Owner]{}, err
	}
	answered, err := c.memberIDs(ctx, op, w.digest)
	if err != nil {
		return Page[Owner]{}, err
	}
	answered[w.own] = struct{}{}
	items, err := c.installedRows(ctx, op, resp, page.Installations, answered)
	if err != nil {
		return Page[Owner]{}, err
	}
	more, err := githubMore(ctx, c.core, op, resp, len(page.Installations) >= min(size, githubRestPerPageMax))
	if err != nil {
		return Page[Owner]{}, err
	}
	if !more {
		if githubwire.SSOWithheld(resp.Header) {
			return Page[Owner]{Items: items, Partial: c.listPartial(resp, len(items), "", w.page)}, nil
		}
		p := c.partial(PartialTokenScoped, len(items))
		p.OmittedAtLeast = 0
		return Page[Owner]{Items: items, Partial: p}, nil
	}
	current := w.page
	w.page++
	next := w.mint()
	return Page[Owner]{Items: items, Next: next, Partial: c.listPartial(resp, len(items), next, current)}, nil
}

func (c *githubClient) installedRows(ctx context.Context, op string, resp *transport.Response, rows []githubwire.RestInstallation, answered map[int64]struct{}) ([]Owner, error) {
	items := make([]Owner, 0, len(rows))
	for i := range rows {
		a := rows[i].Account
		if a == nil {
			return nil, c.core.FailBody(ctx, op, transport.REST(http.MethodGet), resp, errOwnerRowIncomplete)
		}
		if a.Login == "" && a.Slug != "" { // an enterprise account owns no repositories
			continue
		}
		o := Owner{ForgeID: a.ID, Login: a.Login, Kind: ownerKindOf(a.Type), WebURL: a.WebURL}
		if !ownerRowOK(&o) {
			return nil, c.core.FailBody(ctx, op, transport.REST(http.MethodGet), resp, errOwnerRowIncomplete)
		}
		if _, ok := answered[o.ForgeID]; !ok {
			items = append(items, o)
		}
	}
	return items, nil
}

// memberIDs reads GET /user/orgs to its end and answers the ids it names,
// once they hash to want, the first list's digest; otherwise the
// organizations changed between the two lists, [CodeListChanged].
func (c *githubClient) memberIDs(ctx context.Context, op string, want [sha256.Size]byte) (map[int64]struct{}, error) {
	ids := map[int64]struct{}{}
	var digest [sha256.Size]byte
	for page := 1; ; page++ {
		orgs, resp, err := c.orgPage(ctx, op, page, githubRestPerPageMax)
		if err != nil {
			return nil, err
		}
		for i := range orgs {
			ids[orgs[i].ForgeID] = struct{}{}
			digest = githubChain(digest, orgs[i].ForgeID)
		}
		more, err := githubMore(ctx, c.core, op, resp, len(orgs) >= githubRestPerPageMax)
		if err != nil {
			return nil, err
		}
		if len(orgs) == 0 || !more {
			if digest != want {
				fe := c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeListChanged, codes.KindConflict,
					"the account's organizations changed between the walk's two lists")
				fe.Retryable = true
				return nil, fe
			}
			return ids, nil
		}
	}
}

// ownNamespace is the account read's answer as the owner it is.
func (c *githubClient) ownNamespace(ctx context.Context, op string) (Owner, error) {
	user, resp, err := c.readUser(ctx, op)
	if err != nil {
		return Owner{}, err
	}
	o := Owner{ForgeID: user.ID, Login: user.Login, Kind: OwnerUser, WebURL: user.WebURL}
	if !ownerRowOK(&o) {
		return Owner{}, c.core.FailBody(ctx, op, transport.REST(http.MethodGet), resp, errNoAccountID)
	}
	return o, nil
}

// orgPage reads one page of GET /user/orgs at size rows.
func (c *githubClient) orgPage(ctx context.Context, op string, page, size int) ([]Owner, *transport.Response, error) {
	var rows []githubwire.RestOrg
	resp, err := c.readJSON(ctx, op, "GET /user/orgs", "/user/orgs", githubOwnersQuery(page, size), &rows)
	if err != nil {
		return nil, resp, err
	}
	orgs := make([]Owner, 0, len(rows))
	for i := range rows {
		o := Owner{ForgeID: rows[i].ID, Login: rows[i].Login, Kind: OwnerOrg}
		if !ownerRowOK(&o) {
			return nil, resp, c.core.FailBody(ctx, op, transport.REST(http.MethodGet), resp, errOwnerRowIncomplete)
		}
		o.WebURL = c.core.WebBase().JoinPath(o.Login).String()
		orgs = append(orgs, o)
	}
	return orgs, resp, nil
}

// githubOwnersQuery is the page query of one owner list read.
func githubOwnersQuery(page, size int) url.Values {
	return url.Values{
		githubKeyPage:    {strconv.Itoa(page)},
		githubKeyPerPage: {strconv.Itoa(size)},
	}
}

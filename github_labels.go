package forgeapi

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// githubLabelPageMax is the most labels one REST page serves
// (https://docs.github.com/en/rest/issues/labels?apiVersion=2026-03-10#list-labels-for-a-repository,
// per_page "max 100").
const githubLabelPageMax = 100

func (c *githubClient) listLabels(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[Label], error) {
	const op = "ListLabels"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return Page[Label]{}, err
	}
	set, err := githubListOptions(opts)
	if err == nil {
		err = fixedListing(&set, op)
	}
	if err != nil {
		return Page[Label]{}, err
	}
	pc := c.core.PageCall(transport.CallName{Op: op, Scope: repo.Encode()}, &set)
	after, err := githubDecodeAfter(pc, Cursor(set.After))
	if err != nil {
		return Page[Label]{}, err
	}
	if bounded, ok := c.unpagedList[Label](Cursor(set.After)); ok {
		return bounded, nil
	}
	owner, name, _ := strings.Cut(repo.Selector, "/")
	var payload githubwire.DocLabelsPayload
	result, err := c.execute(ctx, op, githubwire.RepoLabels, map[string]any{
		githubVarOwner: owner, paramName: name,
		githubVarFirst: min(set.PageBound, githubwire.RepoOwnedPageCeiling),
		githubVarAfter: githubNullableString(after),
	}, &payload)
	if err != nil {
		return Page[Label]{}, err
	}
	r, err := c.labelsRepo(ctx, op, &result, payload.Repository)
	if err != nil {
		return Page[Label]{}, err
	}
	items := make([]Label, 0, len(r.Labels.Nodes))
	for i := range r.Labels.Nodes {
		n := &r.Labels.Nodes[i]
		items = append(items, uncounted(&Label{
			Name: n.Name, Color: labelColor(n.Color), Description: n.Description, IsDefault: n.IsDefault,
			CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt,
		}))
	}
	next, err := c.documentNext(ctx, op, pc, result.Answer, r.Labels.PageInfo, after)
	if err != nil {
		return Page[Label]{}, err
	}
	page := Page[Label]{Items: items, Next: next, Total: new(r.Labels.TotalCount)}
	if !transport.EqualASCIIFold(r.NameWithOwner, repo.Selector) {
		page.Moved = &Move{ForgeID: r.DatabaseID, To: c.newHomeOf(ctx, op, r.DatabaseID)}
	}
	if result.Partial {
		page.Partial = c.partial(PartialGraphQLPartial, len(items))
	}
	return page, nil
}

// labelsRepo is the repository the labels document answered, or the refusal
// of an answer naming none, or one without its name or its labels.
func (c *githubClient) labelsRepo(ctx context.Context, op string, result *githubDocResult, r *githubwire.DocLabelsRepo) (*githubwire.DocLabelsRepo, error) {
	ex := transport.Document(http.MethodPost)
	switch {
	case r == nil && result.RootFailed:
		return nil, c.core.Fail(ctx, op, ex, result.Answer, "", codes.KindUpstream, "the RepoLabels document could not resolve the repository")
	case r == nil:
		return nil, c.core.Fail(ctx, op, ex, result.Answer, CodeRepoOrPRNotVisible, codes.KindNotFound,
			"the instance resolves no repository of this name the credential can read")
	case r.Labels == nil || r.NameWithOwner == "" || r.Labels.TotalCount < 0:
		return nil, c.core.Fail(ctx, op, ex, result.Answer, CodeValidation, codes.KindUpstream,
			"the RepoLabels document answered a repository without its name or its labels")
	}
	return r, nil
}

func (c *githubClient) addLabels(ctx context.Context, repo RepoRef, target LabelTarget, names []string) error {
	const op = "AddLabels"
	ctx = call(ctx, c.core, op, op)
	number, err := githubLabelItem(repo, target, names)
	if err != nil || len(names) == 0 {
		return err
	}
	if undefined := c.checkDefined(ctx, op, repo, names); undefined != nil {
		return undefined
	}
	_, err = c.send(ctx, "POST /repos/{owner}/{repo}/issues/{number}/labels", &transport.Request{
		Op: op, Method: http.MethodPost, Path: githubRepoRoute(repo, "/issues/"+strconv.Itoa(number)+"/labels"),
		Body: struct {
			Labels []string `json:"labels"`
		}{names},
	})
	return err
}

// githubLabelItem is the number a label change addresses, refused before
// any request where the repository, the target or a name cannot be sent.
func githubLabelItem(repo RepoRef, target LabelTarget, names []string) (int, error) {
	if err := githubCheckRepo(repo); err != nil {
		return 0, err
	}
	number, err := target.number()
	if err != nil {
		return 0, err
	}
	return number, checkLabelNames(names)
}

// checkDefined refuses the first name the first page of repo's labels does
// not define, so an addition writes only labels the repository has: the
// issue route creates a label for a name it lacks.
func (c *githubClient) checkDefined(ctx context.Context, op string, repo RepoRef, names []string) error {
	query := url.Values{"page": {"1"}, githubKeyPerPage: {strconv.Itoa(githubLabelPageMax)}}
	var rows []githubwire.RestLabel
	var moved githubRename
	resp, err := c.readJSON(ctx, op, "GET /repos/{owner}/{repo}/labels", githubRepoRoute(repo, "/labels"), query, &rows)
	if refused := c.repoAnswer(ctx, op, resp, err, &moved); refused != nil {
		return refused
	}
	for _, name := range names {
		if !slices.ContainsFunc(rows, func(r githubwire.RestLabel) bool { return r.Name == name }) {
			code, read := CodeValidation, labelWholeList
			if len(rows) >= githubLabelPageMax {
				code, read = CodeLabelPageTruncated, "which came back full, so the list continues past it"
			}
			return c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, code, codes.KindUpstream,
				"no label named "+name+" on the first page of this repository's labels, bounded at "+strconv.Itoa(githubLabelPageMax)+", "+read)
		}
	}
	return nil
}

func (c *githubClient) removeLabels(ctx context.Context, repo RepoRef, target LabelTarget, names []string) error {
	const op = "RemoveLabels"
	ctx = call(ctx, c.core, op, op)
	number, err := githubLabelItem(repo, target, names)
	if err != nil {
		return err
	}
	item := githubRepoRoute(repo, "/issues/"+strconv.Itoa(number))
	var removed []string
	found := false
	for _, name := range distinctNames(names) {
		path, err := transport.BuildPath(transport.Literal(item+"/labels/"), transport.Name(name))
		if err != nil {
			return afterRemovals(c.core, err, removed)
		}
		resp, err := c.send(ctx, "DELETE /repos/{owner}/{repo}/issues/{number}/labels/{name}", &transport.Request{
			Op: op, Method: http.MethodDelete, Built: path, Answers: []int{http.StatusNotFound},
		})
		switch {
		case err != nil:
			return afterRemovals(c.core, err, removed)
		case resp.Status != http.StatusNotFound:
			removed = append(removed, name)
		case !found:
			var record struct{}
			if _, err := c.readJSON(ctx, op, "GET /repos/{owner}/{repo}/issues/{number}", item, nil, &record); err != nil {
				return afterRemovals(c.core, err, removed)
			}
			found = true
		}
	}
	return nil
}

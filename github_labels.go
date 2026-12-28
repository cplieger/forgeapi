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
		if n.Name == "" && result.Partial {
			continue
		}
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
	case r == nil && result.failedAt(githubwire.RepositoryRoot):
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

// githubLabelBody is the label create and update body
// (https://docs.github.com/en/rest/issues/labels?apiVersion=2026-03-10#create-a-label):
// the colour as six hex digits without its #.
type githubLabelBody struct {
	Name        *string `json:"name,omitempty"`
	NewName     *string `json:"new_name,omitempty"`
	Color       *string `json:"color,omitempty"`
	Description *string `json:"description,omitempty"`
}

// githubBareColor is a #rrggbb colour as GitHub's label routes take it.
func githubBareColor(color *string) *string {
	if color == nil {
		return nil
	}
	return new(strings.TrimPrefix(*color, "#"))
}

func (c *githubClient) createLabel(ctx context.Context, repo RepoRef, req *NewLabel) (Label, error) {
	const op = "CreateLabel"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return Label{}, err
	}
	if err := checkNewLabel(req, labelTakes{}); err != nil {
		return Label{}, err
	}
	body := githubLabelBody{Name: &req.Name, Color: githubBareColor(&req.Color), Description: &req.Description}
	path, err := transport.BuildPath(transport.Literal(githubRepoRoute(repo, "/labels")))
	if err != nil {
		return Label{}, err
	}
	return c.writeLabel(ctx, op, "POST /repos/{owner}/{repo}/labels", http.MethodPost, path, body)
}

func (c *githubClient) editLabel(ctx context.Context, repo RepoRef, name string, req *LabelEdit) (Label, error) {
	const op = "EditLabel"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return Label{}, err
	}
	if err := checkLabelEdit(name, req, labelTakes{}); err != nil {
		return Label{}, err
	}
	body := githubLabelBody{NewName: req.Name, Color: githubBareColor(req.Color), Description: req.Description}
	path, err := githubLabelPath(repo, name)
	if err != nil {
		return Label{}, err
	}
	return c.writeLabel(ctx, op, "PATCH /repos/{owner}/{repo}/labels/{name}", http.MethodPatch, path, body)
}

func (c *githubClient) deleteLabel(ctx context.Context, repo RepoRef, name string) error {
	const op = "DeleteLabel"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return err
	}
	if err := checkLabelName(name); err != nil {
		return err
	}
	path, err := githubLabelPath(repo, name)
	if err != nil {
		return err
	}
	_, err = c.send(ctx, "DELETE /repos/{owner}/{repo}/labels/{name}", &transport.Request{Op: op, Method: http.MethodDelete, Built: path})
	return err
}

// writeLabel sends one label write and answers the label record it returns.
func (c *githubClient) writeLabel(ctx context.Context, op, row, method string, path transport.Path, body githubLabelBody) (Label, error) {
	var record githubwire.RestLabel
	if _, err := c.send(ctx, row, &transport.Request{Op: op, Method: method, Built: path, Body: body, Into: &record}); err != nil {
		return Label{}, err
	}
	return githubLabels([]githubwire.RestLabel{record})[0], nil
}

// githubLabelPath is one repository label's route, its name sent as one
// escaped argument.
func githubLabelPath(repo RepoRef, name string) (transport.Path, error) {
	return transport.BuildPath(transport.Literal(githubRepoRoute(repo, "/labels/")), transport.Name(name))
}

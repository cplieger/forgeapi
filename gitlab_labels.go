package forgeapi

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// gitlabLabelPageMax is the most labels one page serves, GitLab's per_page
// ceiling (doc/api/rest/_index.md "Pagination").
const gitlabLabelPageMax = 100

func (c *gitlabClient) listLabels(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[Label], error) {
	const op = "ListLabels"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return Page[Label]{}, err
	}
	set, err := gitlabListing(opts)
	if err == nil {
		err = fixedListing(&set, op)
	}
	if err != nil {
		return Page[Label]{}, err
	}
	query, walk, err := c.restQuery(op, repo, &set)
	if err != nil {
		return Page[Label]{}, err
	}
	if bounded, ok := c.unpagedList[Label](walk.here()); ok {
		return bounded, nil
	}
	query.Set("with_counts", "true")
	var rows []gitlabwire.RestLabel
	resp, err := c.readListed(ctx, op, "GET /projects/{id}/labels", gitlabProjectRoute(repo, "/labels"), query, nil, &rows)
	if err != nil {
		return Page[Label]{}, err
	}
	moved, err := c.listMoved(ctx, op, resp)
	if err != nil {
		return Page[Label]{}, err
	}
	total, ok := statedTotal(resp.Header, "X-Total")
	if !ok {
		return Page[Label]{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeValidation,
			codes.KindUpstream, "the label list answered an X-Total that is not a count")
	}
	more, err := c.statesNext(ctx, op, resp, walk.page)
	if err != nil {
		return Page[Label]{}, err
	}
	next := walk.next(more)
	return Page[Label]{Items: gitlabLabels(rows), Next: next, Partial: c.pagePartial(len(rows), next, walk.page), Moved: moved, Total: total}, nil
}

func (c *gitlabClient) addLabels(ctx context.Context, repo RepoRef, target LabelTarget, names []string) error {
	const op = "AddLabels"
	ctx = call(ctx, c.core, op, op)
	item, err := gitlabLabelItem(repo, target, names)
	if err != nil || len(names) == 0 {
		return err
	}
	if err := c.checkDefined(ctx, op, repo, names); err != nil {
		return err
	}
	return c.labelUpdate(ctx, op, item, map[string]any{"add_labels": names})
}

func (c *gitlabClient) removeLabels(ctx context.Context, repo RepoRef, target LabelTarget, names []string) error {
	const op = "RemoveLabels"
	ctx = call(ctx, c.core, op, op)
	item, err := gitlabLabelItem(repo, target, names)
	if err != nil || len(names) == 0 {
		return err
	}
	return c.labelUpdate(ctx, op, item, map[string]any{"remove_labels": distinctNames(names)})
}

// gitlabLabelUpdate is the update route of the item a label change
// addresses, and the row it is declared as.
type gitlabLabelUpdate struct {
	row   string
	route []transport.Part
}

// gitlabLabelItem is the update of the item a label change addresses,
// refused before any request where the project, the target or a name cannot
// be sent.
func gitlabLabelItem(repo RepoRef, target LabelTarget, names []string) (gitlabLabelUpdate, error) {
	if err := gitlabCheckRepo(repo); err != nil {
		return gitlabLabelUpdate{}, err
	}
	number, err := target.number()
	if err != nil {
		return gitlabLabelUpdate{}, err
	}
	if err := checkLabelNames(names); err != nil {
		return gitlabLabelUpdate{}, err
	}
	if target.PR.Number != 0 {
		return gitlabLabelUpdate{row: "PUT /projects/{id}/merge_requests/{iid}", route: gitlabProjectRoute(repo, "/merge_requests/"+strconv.Itoa(number))}, nil
	}
	return gitlabLabelUpdate{row: gitlabIssueRow, route: gitlabProjectRoute(repo, "/issues/"+strconv.Itoa(number))}, nil
}

// labelUpdate sends the item update carrying a label change; its answer, the
// item, is not read.
func (c *gitlabClient) labelUpdate(ctx context.Context, op string, item gitlabLabelUpdate, body map[string]any) error {
	path, err := transport.BuildPath(item.route...)
	if err != nil {
		return err
	}
	_, err = c.send(ctx, item.row, &transport.Request{Op: op, Method: http.MethodPut, Built: path, Body: body})
	return err
}

// checkDefined refuses the first name the first page of repo's labels does
// not define, which carries its groups' labels too: the update's add_labels
// creates a project label for a name it lacks (lib/api/issues.rb:127).
func (c *gitlabClient) checkDefined(ctx context.Context, op string, repo RepoRef, names []string) error {
	query := url.Values{"page": {"1"}, gitlabKeyPerPage: {strconv.Itoa(gitlabLabelPageMax)}}
	var rows []gitlabwire.RestLabel
	resp, err := c.readListed(ctx, op, "GET /projects/{id}/labels", gitlabProjectRoute(repo, "/labels"), query, nil, &rows)
	if err != nil {
		return err
	}
	moved, err := c.listMoved(ctx, op, resp)
	if err != nil || moved != nil {
		if err == nil {
			fe := c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeRepoRefStale, codes.KindMoved,
				"this project answered from another address, which on this product is a rename or a transfer; its new home is named here, so re-point the reference that was stored")
			err = movedError(fe, moved.ForgeID, moved.To)
		}
		return err
	}
	more, err := c.statesNext(ctx, op, resp, 1)
	if err != nil {
		return err
	}
	for _, name := range names {
		if !slices.ContainsFunc(rows, func(r gitlabwire.RestLabel) bool { return r.Name == name }) {
			code, read := CodeValidation, labelWholeList
			if more {
				code, read = CodeLabelPageTruncated, "which names a page after it, so the list continues past it"
			}
			return c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, code, codes.KindUpstream,
				"no label named "+name+" on the first page of this project's labels, bounded at "+strconv.Itoa(gitlabLabelPageMax)+", "+read)
		}
	}
	return nil
}

// gitlabLabelBody is the label create and update body
// (lib/api/helpers/label_helpers.rb:8-20).
type gitlabLabelBody struct {
	Archived    *bool   `json:"archived,omitempty"`
	Name        *string `json:"name,omitempty"`
	NewName     *string `json:"new_name,omitempty"`
	Color       *string `json:"color,omitempty"`
	Description *string `json:"description,omitempty"`
}

func (c *gitlabClient) createLabel(ctx context.Context, repo RepoRef, req *NewLabel) (Label, error) {
	const op = "CreateLabel"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return Label{}, err
	}
	if err := checkNewLabel(req, labelTakes{archived: true}); err != nil {
		return Label{}, err
	}
	body := gitlabLabelBody{Name: &req.Name, Color: &req.Color, Description: &req.Description}
	if req.Archived {
		body.Archived = &req.Archived
	}
	return c.writeLabel(ctx, op, "POST /projects/{id}/labels", http.MethodPost, gitlabProjectRoute(repo, "/labels"), body)
}

func (c *gitlabClient) editLabel(ctx context.Context, repo RepoRef, name string, req *LabelEdit) (Label, error) {
	const op = "EditLabel"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return Label{}, err
	}
	if err := checkLabelEdit(name, req, labelTakes{archived: true}); err != nil {
		return Label{}, err
	}
	body := gitlabLabelBody{NewName: req.Name, Color: req.Color, Description: req.Description, Archived: req.Archived}
	return c.writeLabel(ctx, op, "PUT /projects/{id}/labels/{name}", http.MethodPut, gitlabLabelPath(repo, name), body)
}

func (c *gitlabClient) deleteLabel(ctx context.Context, repo RepoRef, name string) error {
	const op = "DeleteLabel"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return err
	}
	if err := checkLabelName(name); err != nil {
		return err
	}
	path, err := transport.BuildPath(gitlabLabelPath(repo, name)...)
	if err != nil {
		return err
	}
	_, err = c.send(ctx, "DELETE /projects/{id}/labels/{name}", &transport.Request{Op: op, Method: http.MethodDelete, Built: path})
	return err
}

// writeLabel sends one label write and answers the label record it returns.
func (c *gitlabClient) writeLabel(ctx context.Context, op, row, method string, route []transport.Part, body gitlabLabelBody) (Label, error) {
	path, err := transport.BuildPath(route...)
	if err != nil {
		return Label{}, err
	}
	var record gitlabwire.RestLabel
	if _, err := c.send(ctx, row, &transport.Request{Op: op, Method: method, Built: path, Body: body, Into: &record}); err != nil {
		return Label{}, err
	}
	return gitlabLabels([]gitlabwire.RestLabel{record})[0], nil
}

// gitlabLabelPath is one project label's route, its name sent as one
// escaped argument, which the route reads as a name or an id
// (lib/api/labels.rb:136).
func gitlabLabelPath(repo RepoRef, name string) []transport.Part {
	return append(gitlabProjectRoute(repo, "/labels/"), transport.Name(name))
}

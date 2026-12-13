package forgeapi

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/giteawire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

func (c *giteaClient) listLabels(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[Label], error) {
	const op = "ListLabels"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return Page[Label]{}, err
	}
	set, err := giteaListOptions(opts)
	if err == nil {
		err = fixedListing(&set, op)
	}
	if err != nil {
		return Page[Label]{}, err
	}
	walk, err := giteaPageWalkAt(c.core.PageCall(op, repo.Encode(), &set), Cursor(set.After))
	if err != nil {
		return Page[Label]{}, err
	}
	if bounded, ok := c.unpagedList[Label](walk.here()); ok {
		return bounded, nil
	}
	query := url.Values{}
	if refused := c.pageQuery(ctx, op, query, &walk, set.PageBound); refused != nil {
		return Page[Label]{}, refused
	}
	var rows []giteawire.Label
	addr := &giteaAddress{named: repo}
	if failed := c.readAt(ctx, op, "GET /repos/{owner}/{repo}/labels", addr, "/labels", query, &rows); failed != nil {
		return Page[Label]{}, failed
	}
	total, ok := statedTotal(addr.answer.Header, "X-Total-Count")
	if !ok {
		return Page[Label]{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, CodeValidation,
			codes.KindUpstream, "the label list answered an X-Total-Count that is not a count")
	}
	moved, err := c.listMoved(ctx, op, addr)
	if err != nil {
		return Page[Label]{}, err
	}
	next := walk.next(len(rows))
	return Page[Label]{Items: giteaLabels(rows), Next: next, Partial: c.pagePartial(len(rows), next, walk.page), Moved: moved, Total: total}, nil
}

// giteaLabelItem is the number a label change addresses, refused before
// any request where the repository, the target or a name cannot be sent.
func giteaLabelItem(repo RepoRef, target LabelTarget, names []string) (int, error) {
	if err := giteaCheckRepo(repo); err != nil {
		return 0, err
	}
	number, err := target.number()
	if err != nil {
		return 0, err
	}
	return number, checkLabelNames(names)
}

func (c *giteaClient) addLabels(ctx context.Context, repo RepoRef, target LabelTarget, names []string) error {
	const op = "AddLabels"
	ctx = call(ctx, c.core, op, op)
	number, err := giteaLabelItem(repo, target, names)
	if err != nil || len(names) == 0 {
		return err
	}
	addr := &giteaAddress{named: repo}
	ids, err := c.labelIDs(ctx, op, addr, names)
	if err != nil {
		return err
	}
	_, err = c.send(ctx, "POST /repos/{owner}/{repo}/issues/{index}/labels", &transport.Request{
		Op: op, Method: http.MethodPost, Path: "/repos/" + repo.Selector + "/issues/" + strconv.Itoa(number) + "/labels",
		Body: struct {
			Labels []int64 `json:"labels"`
		}{ids},
	})
	return err
}

// removeLabels reads the labels the item carries, an organization's
// included, and removes each named one it carries. Gitea's removal takes a
// label's id, so every carried label of a name goes; Forgejo's takes a name,
// resolved to the repository's label before its organization's, or digits
// as an id where no label has that name (routers/api/v1/repo/issue_label.go
// DeleteIssueLabel at each pin), so it is sent the name. A label or item
// gone since the read answers 404 or 422, read as a name not carried.
func (c *giteaClient) removeLabels(ctx context.Context, repo RepoRef, target LabelTarget, names []string) error {
	const op = "RemoveLabels"
	ctx = call(ctx, c.core, op, op)
	number, err := giteaLabelItem(repo, target, names)
	if err != nil || len(names) == 0 {
		return err
	}
	addr := &giteaAddress{named: repo}
	rest := "/issues/" + strconv.Itoa(number) + "/labels"
	var carried []giteawire.Label
	if err := c.readAt(ctx, op, "GET /repos/{owner}/{repo}/issues/{index}/labels", addr, rest, nil, &carried); err != nil {
		return err
	}
	if moved, err := c.listMoved(ctx, op, addr); err != nil || moved != nil {
		if err == nil {
			err = c.stale(ctx, op, addr.answer, moved.To, moved.ForgeID)
		}
		return err
	}
	return c.removeCarried(ctx, op, "/repos/"+repo.Selector+rest+"/", carried, names)
}

// removeCarried removes each of names the item carries, its removals below
// base, answering the first refusal with the names removed before it.
func (c *giteaClient) removeCarried(ctx context.Context, op, base string, carried []giteawire.Label, names []string) error {
	forgejo := c.identified().Product == ProductForgejo
	var removed []string
	for _, name := range distinctNames(names) {
		took := false
		for _, part := range giteaRemovalParts(carried, name, forgejo) {
			path, err := transport.BuildPath(transport.Literal(base), part)
			if err != nil {
				return afterRemovals(c.core, err, removed)
			}
			resp, err := c.send(ctx, "DELETE /repos/{owner}/{repo}/issues/{index}/labels/{id}", &transport.Request{
				Op: op, Method: http.MethodDelete, Built: path, Answers: []int{http.StatusNotFound, http.StatusUnprocessableEntity},
			})
			if err != nil {
				return afterRemovals(c.core, err, removed)
			}
			took = took || resp.Status < http.StatusMultipleChoices
		}
		if took {
			removed = append(removed, name)
		}
	}
	return nil
}

// giteaRemovalParts is the path argument of each removal name takes: every
// carried label's id of that name, or on Forgejo the name once.
func giteaRemovalParts(carried []giteawire.Label, name string, forgejo bool) []transport.Part {
	var parts []transport.Part
	for _, label := range carried {
		if label.Name != name {
			continue
		}
		if forgejo {
			return []transport.Part{transport.Name(name)}
		}
		part := transport.Segment(strconv.FormatInt(label.ID, 10))
		if !slices.Contains(parts, transport.Part(part)) {
			parts = append(parts, part)
		}
	}
	return parts
}

// giteaLabelBody is the label create and edit body (modules/structs/issue_label.go
// CreateLabelOption and EditLabelOption).
type giteaLabelBody struct {
	Exclusive   *bool   `json:"exclusive,omitempty"`
	IsArchived  *bool   `json:"is_archived,omitempty"`
	Name        *string `json:"name,omitempty"`
	Color       *string `json:"color,omitempty"`
	Description *string `json:"description,omitempty"`
}

// giteaLabelTakes is what both products' label writes take.
var giteaLabelTakes = labelTakes{exclusive: true, archived: true}

func (c *giteaClient) createLabel(ctx context.Context, repo RepoRef, req *NewLabel) (Label, error) {
	const op = "CreateLabel"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return Label{}, err
	}
	if err := checkNewLabel(req, giteaLabelTakes); err != nil {
		return Label{}, err
	}
	body := giteaLabelBody{Name: &req.Name, Color: &req.Color, Description: &req.Description, Exclusive: &req.Exclusive, IsArchived: &req.Archived}
	return c.writeLabel(ctx, op, "POST /repos/{owner}/{repo}/labels", http.MethodPost, "/repos/"+repo.Selector+"/labels", body)
}

func (c *giteaClient) editLabel(ctx context.Context, repo RepoRef, name string, req *LabelEdit) (Label, error) {
	const op = "EditLabel"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return Label{}, err
	}
	if err := checkLabelEdit(name, req, giteaLabelTakes); err != nil {
		return Label{}, err
	}
	id, err := c.labelID(ctx, op, repo, name)
	if err != nil {
		return Label{}, err
	}
	body := giteaLabelBody{Name: req.Name, Color: req.Color, Description: req.Description, Exclusive: req.Exclusive, IsArchived: req.Archived}
	return c.writeLabel(ctx, op, "PATCH /repos/{owner}/{repo}/labels/{id}", http.MethodPatch, "/repos/"+repo.Selector+"/labels/"+strconv.FormatInt(id, 10), body)
}

func (c *giteaClient) deleteLabel(ctx context.Context, repo RepoRef, name string) error {
	const op = "DeleteLabel"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return err
	}
	if err := checkLabelName(name); err != nil {
		return err
	}
	id, err := c.labelID(ctx, op, repo, name)
	if err != nil {
		return err
	}
	_, err = c.send(ctx, "DELETE /repos/{owner}/{repo}/labels/{id}", &transport.Request{
		Op: op, Method: http.MethodDelete, Path: "/repos/" + repo.Selector + "/labels/" + strconv.FormatInt(id, 10),
	})
	return err
}

// labelID is the id of repo's own label named name, which both products'
// label routes take in place of the name, read from the first page of the
// repository's labels: a name it lacks, an organization's label's included,
// since these routes reach none of those, is refused as
// [giteaClient.labelIDs] refuses one.
func (c *giteaClient) labelID(ctx context.Context, op string, repo RepoRef, name string) (int64, error) {
	limit, err := c.statedMaximum(ctx, op)
	if err != nil {
		return 0, err
	}
	addr := &giteaAddress{named: repo}
	page, byName, err := c.repoLabels(ctx, op, addr, url.Values{giteaKeyPage: {"1"}, giteaKeyLimit: {strconv.Itoa(limit)}})
	if err != nil {
		return 0, err
	}
	id, ok := byName[name]
	if !ok {
		return 0, c.unresolvedLabel(ctx, op, name, giteaLabelRead{answer: addr.answer, repo: len(page), limit: limit})
	}
	return id, nil
}

// writeLabel sends one label write and answers the label record it returns.
func (c *giteaClient) writeLabel(ctx context.Context, op, row, method, path string, body giteaLabelBody) (Label, error) {
	var record giteawire.Label
	if _, err := c.send(ctx, row, &transport.Request{Op: op, Method: method, Path: path, Body: body, Into: &record}); err != nil {
		return Label{}, err
	}
	return giteaLabels([]giteawire.Label{record})[0], nil
}

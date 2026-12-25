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
	walk, err := giteaPageWalkAt(c.core.PageCall(transport.CallName{Op: op, Scope: repo.Encode()}, &set), Cursor(set.After))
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
	if err := c.movedAt(ctx, op, addr); err != nil {
		return err
	}
	return c.removeCarried(ctx, op, "/repos/"+repo.Selector+rest+"/", carried, names)
}

// removeCarried removes each of names the item carries, its removals below
// base, answering the first refusal with the names removed before it.
func (c *giteaClient) removeCarried(ctx context.Context, op, base string, carried []giteawire.Label, names []string) error {
	forgejo := c.heldProduct() == ProductForgejo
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

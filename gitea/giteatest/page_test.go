package giteatest_test

import (
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
)

func TestTheFakesNextLinkNamesThePageAtTheURLAsked(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitea)
	f.Issues.AddLabel(repo, giteatest.Label{ID: 32, Name: "second", Color: "ededed"})
	_, header, _ := fetch(t, f.APIURL()+"/repos/"+repo+"/labels?limit=1")
	target, ok := strings.CutPrefix(header.Get("Link"), "<")
	target, rel, cut := strings.Cut(target, ">")
	if !ok || !cut || rel != `; rel="next"` || !strings.HasPrefix(target, f.APIURL()+"/repos/"+repo+"/labels?") {
		t.Fatalf("the first page's Link = %q, want the next page alone at the URL asked", header.Get("Link"))
	}
	var labels []struct {
		Name string `json:"name"`
	}
	status, header, body := fetch(t, target)
	if status != http.StatusOK || json.Unmarshal(body, &labels) != nil || len(labels) != 1 || labels[0].Name != "second" || header.Get("Link") != "" {
		t.Errorf("GET the next link %s = %d %s, Link %q, want the second label alone, the last page", target, status, body, header.Get("Link"))
	}
}

func TestAListPageFarPastItsEndHoldsNoRows(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitea)
	if status, body := send(t, http.MethodGet, f.APIURL()+"/repos/"+repo+"/issues?page="+strconv.Itoa(math.MaxInt), ""); status != http.StatusOK || string(body) != "[]" {
		t.Errorf("a list page far past its end = %d %s, want no rows", status, body)
	}
}

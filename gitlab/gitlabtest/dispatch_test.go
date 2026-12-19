package gitlabtest

import (
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestAnInProcessRequestsNextLinkKeepsTheMount(t *testing.T) {
	f := New(t)
	f.AddProject(&Project{ID: 4, Path: "example/example", Name: "example", Visibility: "public", DefaultBranch: "main"})
	for i, name := range []string{"first", "second"} {
		f.Issues.AddLabel(4, Label{ID: int64(31 + i), Name: name, Color: "#EDEDED"})
	}
	r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.APIURL()+"/projects/4/labels?per_page=1", http.NoBody)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	got := httptest.NewRecorder()
	f.serve(got, r)
	if link, want := got.Header().Get("Link"), "<"+f.APIURL()+`/projects/4/labels?page=2&per_page=1>; rel="next"`; got.Code != http.StatusOK || link != want {
		t.Errorf("an in-process GET of the labels = %d, Link %q, want %s", got.Code, link, want)
	}
}

func TestAFindingsPageFarFromItsStartAnswersNoOverflow(t *testing.T) {
	f := New(t)
	f.Security.Add(&Vulnerability{ID: 1, Project: "example/example", Title: "t", Severity: "HIGH", State: "DETECTED", ReportType: "SAST"})
	for after, want := range map[string]int{"page:-5": 1, "page:" + strconv.Itoa(math.MaxInt): 0} {
		t.Run(strings.ReplaceAll(after, ":", " "), func(t *testing.T) {
			req := &docRequest{Query: "reportType: [SAST] state: [DETECTED]", Variables: docVariables{After: &after}}
			scope := map[string]any{}
			f.mu.Lock()
			f.Security.page(scope, func(string) bool { return true }, req)
			f.mu.Unlock()
			vulns, _ := scope[keyVulns].(map[string]any)
			nodes, _ := vulns[keyNodes].([]any)
			info, _ := vulns[keyPageInfo].(map[string]any)
			if nodes == nil || len(nodes) != want || info[keyHasNextPage] != false {
				t.Errorf("the findings page = %v, want %d of the one finding and no next page", scope[keyVulns], want)
			}
		})
	}
}

package githubtest_test

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

func next(t *testing.T, link string) string {
	t.Helper()
	target, ok := strings.CutPrefix(link, "<")
	target, rel, cut := strings.Cut(target, ">")
	if !ok || !cut || rel != `; rel="next"` {
		t.Fatalf("Link %q names no one next page", link)
	}
	return target
}

func TestTheFakesNextLinkNamesThePageAtTheURLAsked(t *testing.T) {
	f := seeded(t, forgeapi.ProductGHES)
	f.Issues.AddLabel("example/example", &githubtest.Label{ID: 32, Name: "second", Color: "ededed"})
	_, header, _ := fetchAs(t, f.APIURL()+"/repos/example/example/labels?per_page=1")
	target := next(t, header.Get("Link"))
	if !strings.HasPrefix(target, f.APIURL()+"/repos/example/example/labels?") {
		t.Fatalf("the first page's Link = %q, want the next page at the URL asked", header.Get("Link"))
	}
	var labels []struct {
		Name string `json:"name"`
	}
	status, header, body := fetchAs(t, target)
	if status != http.StatusOK || json.Unmarshal(body, &labels) != nil || len(labels) != 1 || labels[0].Name != "second" || header.Get("Link") != "" {
		t.Errorf("GET the next link %s = %d %s, Link %q, want the second label alone, the last page", target, status, body, header.Get("Link"))
	}
}

func TestADependabotListPagesByItsAfterCursor(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitHubCom)
	for n, created := range map[int]string{1: "2026-01-02T00:00:00Z", 2: "2026-01-01T00:00:00Z"} {
		f.Security.Add("example/example", githubtest.AlertDependabot, map[string]any{"number": n, "state": "open", "created_at": created})
	}
	at := f.APIURL() + "/repos/example/example/dependabot/alerts"
	alert := func(target string) (int, http.Header) {
		t.Helper()
		status, header, body := fetchAs(t, target)
		var alerts []struct {
			Number int `json:"number"`
		}
		if status != http.StatusOK || json.Unmarshal(body, &alerts) != nil || len(alerts) != 1 {
			t.Fatalf("GET %s = %d %s, want one alert", target, status, body)
		}
		return alerts[0].Number, header
	}
	first, header := alert(at + "?per_page=1")
	target := next(t, header.Get("Link"))
	u, err := url.Parse(target)
	if first != 1 || err != nil || !strings.HasPrefix(target, at+"?") || u.Query().Get("after") == "" || u.Query().Get("per_page") != "1" {
		t.Fatalf("the first page = alert %d, next %q, want alert 1, the newest created, then the list at a cursor and per_page=1", first, target)
	}
	if second, header := alert(target); second != 2 || header.Get("Link") != "" {
		t.Errorf("the page the next link names = alert %d, Link %q, want alert 2 and no further page", second, header.Get("Link"))
	}
	after := base64.StdEncoding.EncodeToString([]byte("cursor:" + strconv.Itoa(math.MaxInt)))
	if status, body := fetch(t, at+"?after="+url.QueryEscape(after)); status != http.StatusOK || string(body) != "[]" {
		t.Errorf("GET a Dependabot page far past its end = %d %s, want no rows", status, body)
	}
}

// Every alert list answers newest created first, each list's default sort and
// direction, whether a fixture states the time as a time.Time or as its text. The
// newer is alert 1 added last in two cases and alert 2 added first in the others, so
// no order of the numbers and no order of adding answers every case.
func TestEveryAlertListAnswersNewestCreatedFirst(t *testing.T) {
	newer, older := time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC), time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	type alert struct {
		created any
		number  int
	}
	for name, c := range map[string]struct {
		added [2]alert
		want  [2]int
	}{
		"alert_1_newer_added_last_as_a_time":  {[2]alert{{older.Format(time.RFC3339), 2}, {newer, 1}}, [2]int{1, 2}},
		"alert_1_newer_added_last_as_text":    {[2]alert{{older, 2}, {newer.Format(time.RFC3339), 1}}, [2]int{1, 2}},
		"alert_2_newer_added_first_as_a_time": {[2]alert{{newer, 2}, {older.Format(time.RFC3339), 1}}, [2]int{2, 1}},
		"alert_2_newer_added_first_as_text":   {[2]alert{{newer.Format(time.RFC3339), 2}, {older, 1}}, [2]int{2, 1}},
	} {
		t.Run(name, func(t *testing.T) {
			for _, class := range []githubtest.AlertClass{githubtest.AlertCode, githubtest.AlertDependabot, githubtest.AlertSecret} {
				t.Run(string(class), func(t *testing.T) {
					f := seeded(t, forgeapi.ProductGitHubCom)
					for _, a := range c.added {
						f.Security.Add("example/example", class, map[string]any{"number": a.number, "state": "open", "created_at": a.created})
					}
					status, _, body := fetchAs(t, f.APIURL()+"/repos/example/example/"+string(class)+"/alerts")
					var alerts []struct {
						Number int `json:"number"`
					}
					if err := json.Unmarshal(body, &alerts); status != http.StatusOK || err != nil || len(alerts) != 2 || [2]int{alerts[0].Number, alerts[1].Number} != c.want {
						t.Errorf("GET the %s alerts = %d %s, want alerts %v, newest created first", class, status, body, c.want)
					}
				})
			}
		})
	}
}

func TestAListFarPastItsStartAnswersNoOverflow(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitHubCom)
	f.Issues.AddLabel("example/example", &githubtest.Label{ID: 32, Name: "second", Color: "ededed"})
	if status, body := fetch(t, f.APIURL()+"/repos/example/example/issues?page="+strconv.Itoa(math.MaxInt)); status != http.StatusOK || string(body) != "[]" {
		t.Errorf("GET a list page far past its end = %d %s, want no rows", status, body)
	}
	r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.APIURL()+"/graphql",
		strings.NewReader(`{"operationName":"RepoLabels","variables":{"owner":"example","name":"example","after":"1","first":`+strconv.Itoa(math.MaxInt)+`}}`))
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	r.Header.Set("Authorization", "Bearer ghp_example")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatalf("POST RepoLabels: %v", err)
	}
	defer resp.Body.Close()
	var doc struct {
		Data struct {
			Repository struct {
				Labels struct {
					Nodes []struct {
						Name string `json:"name"`
					} `json:"nodes"`
				} `json:"labels"`
			} `json:"repository"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("RepoLabels after 1, first MaxInt = %d: %v", resp.StatusCode, err)
	}
	if nodes := doc.Data.Repository.Labels.Nodes; len(nodes) != 1 || nodes[0].Name != "second" {
		t.Errorf("RepoLabels after 1, first MaxInt = %+v, want the second label alone", nodes)
	}
}

func fetch(t *testing.T, target string) (int, []byte) {
	t.Helper()
	status, _, body := fetchAs(t, target)
	return status, body
}

func fetchAs(t *testing.T, target string, accept ...string) (int, http.Header, []byte) {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, target, strings.NewReader(""))
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	r.Header.Set("Authorization", "Bearer ghp_example")
	for _, line := range accept {
		if line != "" {
			r.Header.Add("Accept", line)
		}
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, b
}

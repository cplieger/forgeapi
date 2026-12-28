package forgeapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// loweredSite is a Gitea whose every list holds rows 1 to total, a label named
// after its repository or organization, or an approving review, and that cuts each page
// at most, whatever limit is asked for (gitea-src services/convert/utils.go,
// ToCorrectPageSize). Its clock is the client's.
type loweredSite struct {
	*giteaHarness
	most atomic.Int64
	now  atomic.Int64
	// asked counts the reads of the settings, and settings answers one in place
	// of the site.
	asked    atomic.Int64
	settings atomic.Pointer[http.HandlerFunc]
}

func newLoweredSite(t *testing.T, total int) *loweredSite {
	t.Helper()
	s := &loweredSite{}
	s.most.Store(giteaTestMaxItems)
	in := giteaNewInstance()
	in.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		most := int(s.most.Load())
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v1/settings/api" {
			s.asked.Add(1)
			if answer := s.settings.Load(); answer != nil {
				(*answer)(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]int{"max_response_items": most, "default_git_trees_per_page": 10 * most})
			return
		}
		page, _ := strconv.Atoi(r.URL.Query().Get(giteaKeyPage))
		limit, _ := strconv.Atoi(r.URL.Query().Get(giteaKeyLimit))
		limit = min(limit, most)
		rows := []map[string]any{}
		for id := (page-1)*limit + 1; id <= min(page*limit, total); id++ {
			rows = append(rows, map[string]any{
				"id": id, "name": path.Base(path.Dir(r.URL.Path)) + "-" + strconv.Itoa(id), "color": "ededed",
				"state": "APPROVED", "user": map[string]any{"id": id, "login": "r" + strconv.Itoa(id)},
			})
		}
		w.Header().Set("X-Total-Count", strconv.Itoa(total))
		_ = json.NewEncoder(w).Encode(rows)
	}))
	t.Cleanup(in.server.Close)
	start := time.Now()
	s.giteaHarness = giteaNewHarnessOver(t, in, func() time.Time { return start.Add(time.Duration(s.now.Load())) })
	return s
}

func TestAGiteaListIsWholeAfterTheSiteLoweredItsPageSize(t *testing.T) {
	for name, total := range map[string]int{"70": 70, "130": 130} {
		t.Run(name, func(t *testing.T) {
			s := newLoweredSite(t, total)
			all := func() int {
				t.Helper()
				rows, err := ListAll(t.Context(), func(ctx context.Context, opts ...ListOption) (Page[Label], error) {
					return s.client.ListLabels(ctx, giteaTestRef(), opts...)
				}, func(l Label) string { return l.Name })
				if err != nil {
					t.Fatalf("ListAll = %v", err)
				}
				return len(rows)
			}
			if n := all(); n != total {
				t.Fatalf("before: %d labels, want %d", n, total)
			}
			s.most.Store(20)
			s.now.Store(int64(60 * time.Second))
			if n := all(); n != total {
				t.Errorf("a minute after the page size fell to 20: %d labels, want %d", n, total)
			}
		})
	}
}

func TestAGiteaWalkOverALoweredPageSizeStartsAgain(t *testing.T) {
	s := newLoweredSite(t, 70)
	first, err := s.client.ListLabels(t.Context(), giteaTestRef())
	if err != nil || first.Next == "" {
		t.Fatalf("Setup: ListLabels = %+v, %v, want a second page", first, err)
	}
	s.most.Store(20)
	s.now.Store(int64(60 * time.Second))
	if page, err := s.client.ListLabels(t.Context(), giteaTestRef(), WithAfter(first.Next)); !refusedWith(err, CodeCursorInvalid) {
		t.Errorf("ListLabels from a page of the old size = %d rows, next %q, %v, want %s", len(page.Items), page.Next, err, CodeCursorInvalid)
	}
}

func TestAGiteaPageSizeIsAskedForOnceAMinute(t *testing.T) {
	s := newLoweredSite(t, 10)
	if n, err := s.driver.treePageSize(t.Context(), "ListDir"); err != nil || n != 10*giteaTestMaxItems {
		t.Fatalf("Setup: treePageSize = %d, %v", n, err)
	}
	s.asked.Store(0)
	for _, step := range []struct {
		at    time.Duration
		asked int64
	}{{59 * time.Second, 0}, {60 * time.Second, 1}, {119 * time.Second, 1}, {120 * time.Second, 2}} {
		s.now.Store(int64(step.at))
		for range 3 {
			if _, err := s.client.ListLabels(t.Context(), giteaTestRef()); err != nil {
				t.Fatal(err)
			}
		}
		if n := s.asked.Load(); n != step.asked {
			t.Errorf("after %v the settings were read %d times, want %d", step.at, n, step.asked)
		}
	}
}

func TestAGiteaPageSizeOutlivesASettingsPageThatSaysNothing(t *testing.T) {
	defer func(was time.Duration) { giteaRefreshWait = was }(giteaRefreshWait)
	giteaRefreshWait = 50 * time.Millisecond
	for name, answer := range map[string]http.HandlerFunc{
		"it_fails": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) },
		"it_states_none": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"default_git_trees_per_page":1000}`))
		},
		"it_never_answers": func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
	} {
		t.Run(name, func(t *testing.T) {
			s := newLoweredSite(t, 60)
			s.settings.Store(&answer)
			s.now.Store(int64(61 * time.Second))
			for range 2 {
				page, err := s.client.ListLabels(t.Context(), giteaTestRef())
				if err != nil || len(page.Items) != giteaTestMaxItems || page.Next == "" {
					t.Errorf("ListLabels = %d rows, next %q, %v, want a page of the size known before", len(page.Items), page.Next, err)
				}
			}
			if n := s.asked.Load(); n != 1 {
				t.Errorf("the settings were read %d times, want once in this minute", n)
			}
		})
	}
}

func TestOneCallerAsksForTheGiteaPageSizeAndTheOthersGoOn(t *testing.T) {
	defer func(was time.Duration) { giteaRefreshWait = was }(giteaRefreshWait)
	giteaRefreshWait = time.Hour
	s := newLoweredSite(t, 10)
	asked, release := make(chan struct{}), make(chan struct{})
	var wait http.HandlerFunc = func(w http.ResponseWriter, _ *http.Request) {
		close(asked)
		<-release
		_, _ = w.Write([]byte(`{"max_response_items":50}`))
	}
	s.settings.Store(&wait)
	s.now.Store(int64(61 * time.Second))
	first := make(chan error)
	go func() {
		_, err := s.client.ListLabels(t.Context(), giteaTestRef())
		first <- err
	}()
	<-asked
	if _, err := s.client.ListLabels(t.Context(), giteaTestRef()); err != nil {
		t.Errorf("ListLabels while another call asks = %v, want its page", err)
	}
	close(release)
	if err := <-first; err != nil {
		t.Errorf("the call that asked = %v", err)
	}
}

// Within the minute after the change the client still asks for the old size. What
// it then cannot read whole it says so of.
func TestAShortGiteaPageThatIsNotTheEndIsToldAsOne(t *testing.T) {
	s := newLoweredSite(t, 30)
	s.most.Store(20)
	const op = "ReadPR"
	repo, _, _ := strings.Cut(giteaTestRef().Selector, "/")
	name := strings.TrimPrefix(giteaTestRef().Selector, repo+"/") + "-21"
	if err := s.client.DeleteLabel(t.Context(), giteaTestRef(), name); !refusedWith(err, CodeLabelPageTruncated) {
		t.Errorf("DeleteLabel of a label past the page = %v, want %s", err, CodeLabelPageTruncated)
	}
	_, err := s.driver.labelIDs(t.Context(), "AddLabels", &giteaAddress{named: giteaTestRef()}, []string{name})
	if fe, ok := errors.AsType[*transport.Failure](err); !ok || fe.Code != CodeLabelPageTruncated {
		t.Errorf("labelIDs of a label past the page = %v, want %s", err, CodeLabelPageTruncated)
	}
	if _, whole, found, err := s.driver.orgLabels(t.Context(), "AddLabels", &giteaAddress{named: giteaTestRef()}, giteaTestMaxItems); err != nil || whole || !found {
		t.Errorf("orgLabels = whole %v, found %v, %v, want a page that is not the whole list", whole, found, err)
	}
	item := PullRequest{Ref: PRRef{Number: 1}, Action: ActionState{Approvals: CountUnknown, ChangesRequested: CountUnknown}}
	if _, err := s.driver.applyReviews(t.Context(), op, &giteaAddress{named: giteaTestRef()}, &item); err != nil ||
		item.Action.Approvals != CountUnknown || item.Partial == nil || item.Partial.Reason != PartialPaginationCap {
		t.Errorf("applyReviews = %+v with %+v, %v, want unknown counts and the mark", item.Action, item.Partial, err)
	}
	if reviews, cut, err := s.driver.lastReviews(t.Context(), op, giteaTestRef(), 1); err != nil || !cut {
		t.Errorf("lastReviews = %d reviews, cut %v, %v, want them told as cut", len(reviews), cut, err)
	}
}

func TestAGiteaTreePageSizeIsReadAgain(t *testing.T) {
	s := newLoweredSite(t, 1)
	for _, step := range []struct {
		at   time.Duration
		most int64
		want int
	}{{0, 50, 500}, {59 * time.Second, 20, 500}, {60 * time.Second, 20, 200}} {
		s.now.Store(int64(step.at))
		s.most.Store(step.most)
		if n, err := s.driver.treePageSize(t.Context(), "ListDir"); err != nil || n != step.want {
			t.Errorf("after %v: treePageSize = %d, %v, want %d", step.at, n, err, step.want)
		}
	}
}

package forgeapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

// loweredSite is a Gitea holding labels 1 to total and cutting each page at
// most, whatever limit is asked for (gitea-src services/convert/utils.go,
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
			_ = json.NewEncoder(w).Encode(map[string]int{"max_response_items": most})
			return
		}
		page, _ := strconv.Atoi(r.URL.Query().Get(giteaKeyPage))
		limit, _ := strconv.Atoi(r.URL.Query().Get(giteaKeyLimit))
		limit = min(limit, most)
		rows := []map[string]any{}
		for id := (page-1)*limit + 1; id <= min(page*limit, total); id++ {
			rows = append(rows, map[string]any{"id": id, "name": "label-" + strconv.Itoa(id), "color": "ededed"})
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

func TestAGiteaLabelPastAShortPageIsNotTakenForMissing(t *testing.T) {
	s := newLoweredSite(t, 70)
	s.most.Store(20) // within the minute: the client still asks for 50
	if err := s.client.DeleteLabel(t.Context(), giteaTestRef(), "label-21"); !refusedWith(err, CodeLabelPageTruncated) {
		t.Errorf("DeleteLabel of a label past the page = %v, want %s", err, CodeLabelPageTruncated)
	}
}

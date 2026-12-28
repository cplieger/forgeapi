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
// ToCorrectPageSize), 0 answering its settings with a failure. Its clock is the
// client's.
type loweredSite struct {
	*giteaHarness
	most atomic.Int64
	now  atomic.Int64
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
			if most == 0 {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]int{"max_response_items": most})
			return
		}
		if most == 0 {
			most = giteaTestMaxItems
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
			s.now.Store(int64(giteaSettingsLife))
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
	s.now.Store(int64(giteaSettingsLife))
	if page, err := s.client.ListLabels(t.Context(), giteaTestRef(), WithAfter(first.Next)); !refusedWith(err, CodeCursorInvalid) {
		t.Errorf("ListLabels from a page of the old size = %d rows, next %q, %v, want %s", len(page.Items), page.Next, err, CodeCursorInvalid)
	}
}

func TestAGiteaPageSizeOutlivesAFailedRead(t *testing.T) {
	s := newLoweredSite(t, 10)
	s.most.Store(0)
	s.now.Store(int64(giteaSettingsLife))
	if page, err := s.client.ListLabels(t.Context(), giteaTestRef()); err != nil || len(page.Items) != 10 {
		t.Errorf("ListLabels while the settings do not answer = %d rows, %v, want the 10 there are", len(page.Items), err)
	}
}

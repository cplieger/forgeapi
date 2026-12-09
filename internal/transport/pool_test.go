package transport

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"
)

// poolAnswers is a fake answering each path with GitHub's or GitLab's
// figures for the pool named, counting each path's requests.
type poolAnswers struct {
	answers map[string][2]string
	sent    map[string]int
	mu      sync.Mutex
}

func (p *poolAnswers) count(path string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sent[path]
}

// poolConn opens a connection of product over a fake that answers each path
// with the pool and remaining figure answers names, recording every attempt
// the hook sees.
func poolConn(t *testing.T, product Product, answers map[string][2]string, reserve int) (*Conn, *poolAnswers, *[]Attempt) {
	t.Helper()
	fake := &poolAnswers{answers: answers, sent: map[string]int{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path[len("/api/v1"):]
		fake.mu.Lock()
		fake.sent[path]++
		fake.mu.Unlock()
		a := fake.answers[path]
		h := w.Header()
		reset := strconv.FormatInt(time.Now().Add(time.Minute).Unix(), 10)
		switch product {
		case ProductGitLab:
			h.Set("RateLimit-Name", a[0])
			h.Set("RateLimit-Remaining", a[1])
			h.Set("RateLimit-Limit", "2000")
			h.Set("RateLimit-Reset", reset)
		default:
			h.Set("X-RateLimit-Resource", a[0])
			h.Set("X-RateLimit-Remaining", a[1])
			h.Set("X-RateLimit-Limit", "5000")
			h.Set("X-RateLimit-Reset", reset)
		}
		h.Set("Content-Type", "application/json")
		if _, err := io.WriteString(w, `{}`); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	var mu sync.Mutex
	seen := &[]Attempt{}
	hook := withAttemptHook(AttemptHook{Before: func(_ context.Context, a Attempt) error {
		mu.Lock()
		defer mu.Unlock()
		*seen = append(*seen, a)
		return nil
	}})
	opts := testOptions()
	opts.Family = product
	c := openConnWith(t, Config{WebBaseURL: srv.URL}, opts, withMutationReserve(reserve), hook)
	return c, fake, seen
}

// readVariant sends one read of op's row "GET path" under variant v, the
// row naming pool.
func readVariant(t *testing.T, c *Conn, op, v, pool, path string) error {
	t.Helper()
	ctx := WithVariant(Call(t.Context(), op), v)
	_, err := c.Do(ctx, &Request{Op: op, Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: path, Row: Row{Name: "GET " + path, Pool: pool}})
	return err
}

// TestAnAttemptCarriesItsRowsPoolBeforeAnyAnswer holds a fresh connection's
// first attempt to its row's pool and variant: nothing has answered, so the
// pool can only come from the row.
func TestAnAttemptCarriesItsRowsPoolBeforeAnyAnswer(t *testing.T) {
	c, _, seen := poolConn(t, ProductGitHub, map[string][2]string{"/user/repos": {"core", "4000"}}, 10)
	if got := c.PoolOf("ListRepos", &Row{Name: "GET /user/repos", Pool: "core"}); got != "core" {
		t.Errorf("PoolOf before any answer = %q, want core", got)
	}
	if err := readVariant(t, c, "ListRepos", "ListRepos:credential", "core", "/user/repos"); err != nil {
		t.Fatalf("ListRepos = %v, want nil", err)
	}
	if len(*seen) != 1 || (*seen)[0].Pool != "core" || (*seen)[0].Variant != "ListRepos:credential" {
		t.Errorf("attempts = %+v, want one on pool core, variant ListRepos:credential", *seen)
	}
}

// TestARestReadIsAdmittedWhileTheDocumentPoolIsHeld holds a fresh client's
// REST read to its own pool: with graphql at the reserve, a read whose row
// names core is sent and one whose row names graphql is held, although no
// answer of the REST read's operation has been read.
func TestARestReadIsAdmittedWhileTheDocumentPoolIsHeld(t *testing.T) {
	c, fake, _ := poolConn(t, ProductGitHub, map[string][2]string{
		"/graphql":    {"graphql", "5"},
		"/user/repos": {"core", "4000"},
	}, 10)
	if err := readVariant(t, c, "ListRepos", "ListRepos:owner", "graphql", "/graphql"); err != nil {
		t.Fatalf("Setup: the owner's document = %v, want nil", err)
	}
	if err := readVariant(t, c, "ListRepos", "ListRepos:credential", "core", "/user/repos"); err != nil {
		t.Errorf("the REST read with graphql held = %v, want it sent: its row names core", err)
	}
	if err := readVariant(t, c, "ListRepos", "ListRepos:owner", "graphql", "/graphql"); !IsDeferred(err) {
		t.Errorf("the document with graphql at 5 under a reserve of 10 = %v, want the deferral", err)
	}
	if got := fake.count("/user/repos"); got != 1 {
		t.Errorf("the instance saw %d REST read(s), want 1", got)
	}
}

// TestAKnownPoolRefinesARowAndAnUnknownLabelNever holds the refinement to the
// product's pool constants: GitLab answering a row under its files throttle
// moves the row there until an answer names the row's own throttle again, and
// a label no constant spells leaves the row's pool. Another row of the
// operation keeps its own pool throughout.
func TestAKnownPoolRefinesARowAndAnUnknownLabelNever(t *testing.T) {
	const row = "throttle_authenticated_api"
	projects := Row{Name: "GET /projects", Pool: row}
	other := Row{Name: "GET /groups/{owner}/projects", Pool: row}
	c, fake, seen := poolConn(t, ProductGitLab, map[string][2]string{"/projects": {"throttle_authenticated_files_api", "900"}}, 10)
	read := func() {
		t.Helper()
		if err := readVariant(t, c, "ListRepos", "ListRepos:credential", row, "/projects"); err != nil {
			t.Fatalf("Setup: ListRepos = %v, want nil", err)
		}
	}
	read()
	if got := c.PoolOf("ListRepos", &projects); got != "throttle_authenticated_files_api" {
		t.Errorf("PoolOf after a files-throttle answer = %q, want throttle_authenticated_files_api", got)
	}
	if got := c.PoolOf("ListRepos", &other); got != row {
		t.Errorf("PoolOf another row of the operation = %q, want its own %s", got, row)
	}
	fake.mu.Lock()
	fake.answers["/projects"] = [2]string{row, "900"}
	fake.mu.Unlock()
	read()
	if got := c.PoolOf("ListRepos", &projects); got != row {
		t.Errorf("PoolOf after an answer naming the row's own throttle = %q, want %s", got, row)
	}
	fake.mu.Lock()
	fake.answers["/projects"] = [2]string{"my_throttle", "900"}
	fake.mu.Unlock()
	read()
	read()
	if got := c.PoolOf("ListRepos", &projects); got != row {
		t.Errorf("PoolOf after an unknown label = %q, want %s", got, row)
	}
	want := []string{row, "throttle_authenticated_files_api", row, row}
	if len(*seen) != len(want) {
		t.Fatalf("attempts = %+v, want %d", *seen, len(want))
	}
	for i, pool := range want {
		if (*seen)[i].Pool != pool {
			t.Errorf("attempt %d pool = %q, want %q", i+1, (*seen)[i].Pool, pool)
		}
	}
}

// TestAGiteaFamilyExchangeIsChargedToTheService holds the Gitea family's
// exchanges to its one pool, a hand-built one included.
func TestAGiteaFamilyExchangeIsChargedToTheService(t *testing.T) {
	c, _, seen := poolConn(t, ProductGitea, map[string][2]string{}, 10)
	if err := readOp(t, c, "Whoami", "/user"); err != nil {
		t.Fatalf("Whoami = %v, want nil", err)
	}
	if len(*seen) != 1 || (*seen)[0].Pool != "service" {
		t.Errorf("attempts = %+v, want one on pool service", *seen)
	}
}

// TestAnAttemptReservesAndCarriesItsRowsPrice holds a call's row to what
// admission reserves and what the hook is told: the row's estimate whole, a
// row stating none reading as 1, and the row's secondary points.
func TestAnAttemptReservesAndCarriesItsRowsPrice(t *testing.T) {
	c, fake, seen := poolConn(t, ProductGitHub, map[string][2]string{"/user/repos": {"core", "12"}}, 10)
	send := func(v string, row Row) error {
		ctx := WithVariant(Call(t.Context(), "ListRepos"), v)
		row.Name, row.Pool = "GET /user/repos", "core"
		_, err := c.Do(ctx, &Request{Op: "ListRepos", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user/repos", Row: row})
		return err
	}
	if err := send("ListRepos:credential", Row{Estimate: 1, Points: 1}); err != nil {
		t.Fatalf("Setup: the first read = %v, want nil", err)
	}
	if err := send("ListRepos:owner", Row{Estimate: 3, Points: 5}); !IsDeferred(err) {
		t.Errorf("a 3-unit read at 12 with the reserve at 10 = %v, want it deferred", err)
	}
	if err := send("ListRepos:owner", Row{Points: 5}); err != nil {
		t.Errorf("a read whose row states no estimate at 12 = %v, want it admitted at 1", err)
	}
	if got := fake.count("/user/repos"); got != 2 {
		t.Errorf("requests sent = %d, want 2: the held read sends nothing", got)
	}
	if len(*seen) != 2 || (*seen)[0].Estimate != 1 || (*seen)[0].Points != 1 || (*seen)[1].Estimate != 1 || (*seen)[1].Points != 5 {
		t.Errorf("attempts = %+v, want estimate 1 at 1 point, then 1 at 5", *seen)
	}
}

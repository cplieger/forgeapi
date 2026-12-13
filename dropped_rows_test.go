package forgeapi

import (
	"encoding/json/jsontext"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode"

	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// droppedConns is one connection per product a dropped row is sent on, over
// one instance answering {} to every request, with the count of what arrived.
func droppedConns(t *testing.T) (map[spec.Product]*transport.Conn, *atomic.Int32) {
	t.Helper()
	sent := new(atomic.Int32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sent.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(srv.Close)
	opts := []Option{WithWireTransport(srv.Client().Transport), WithPlaintextHTTP(true), WithPrivateAddresses(true)}
	gh, err := githubOpen(&Connection{WebBaseURL: srv.URL, Credential: tokens("unit-placeholder")}, time.Now, opts...)
	if err != nil {
		t.Fatalf("Setup: githubOpen = %v", err)
	}
	gl, err := gitlabOpen(&Connection{WebBaseURL: srv.URL, Credential: tokens("unit-placeholder")}, time.Now, opts...)
	if err != nil {
		t.Fatalf("Setup: gitlabOpen = %v", err)
	}
	return map[spec.Product]*transport.Conn{spec.GitHub: gh.core, spec.GitLab: gl.core}, sent
}

// droppedFromAnswer reads its whole value through the v2 method, which the
// decoder calls with every member name inside.
type droppedFromAnswer struct{ raw jsontext.Value }

func (r *droppedFromAnswer) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	v, err := dec.ReadValue()
	r.raw = v
	return err
}

// droppedTypes is each answer type that can fill member name as encoding/json
// matches a member: by name behind a slice and a pointer, by a name differing
// in case alone, through a promoted embedded struct, and as any member a map,
// an interface or a v2 unmarshaler takes.
func droppedTypes(name string) []struct {
	name string
	into reflect.Type
} {
	leaf := func(tag string) reflect.Type {
		return reflect.StructOf([]reflect.StructField{{Name: "Member", Type: reflect.TypeFor[string](), Tag: reflect.StructTag(`json:"` + tag + `"`)}})
	}
	parts := strings.Split(name, "_")
	for i, p := range parts {
		parts[i] = strings.ToUpper(p[:1]) + p[1:]
	}
	return []struct {
		name string
		into reflect.Type
	}{
		{name: "nested", into: reflect.SliceOf(reflect.StructOf([]reflect.StructField{{Name: "Parent", Type: reflect.PointerTo(leaf(name)), Tag: `json:"parent"`}}))},
		{name: "case_variant_" + strings.Join(parts, "_"), into: leaf(strings.Join(parts, "_"))},
		{name: "embedded", into: reflect.StructOf([]reflect.StructField{{Name: "Promoted", Type: leaf(name), Anonymous: true}})},
		{name: "a_map", into: reflect.TypeFor[map[string]any]()},
		{name: "an_any", into: reflect.TypeFor[any]()},
		{name: "a_v2_unmarshaler", into: reflect.TypeFor[droppedFromAnswer]()},
	}
}

// rowCase is a row's subtest name, with no space, slash or brace.
func rowCase(e *spec.Entry, row *spec.Row) string {
	words := strings.FieldsFunc(row.Name, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' })
	return string(e.Product) + "_" + e.Op() + "_" + strings.Join(words, "_")
}

// TestARowRefusesAnAnswerTypeThatCanReadItsDroppedMembers holds every row
// stating dropped members to the transport's refusal, before anything is
// sent, of each answer type that can fill one, and to sending a type that
// names none.
func TestARowRefusesAnAnswerTypeThatCanReadItsDroppedMembers(t *testing.T) {
	conns, sent := droppedConns(t)
	rows := 0
	for i := range spec.Table {
		e := &spec.Table[i]
		for j := range e.Rows {
			row := &e.Rows[j]
			if len(row.Dropped) == 0 {
				continue
			}
			rows++
			t.Run(rowCase(e, row), func(t *testing.T) {
				conn, ok := conns[e.Product]
				if !ok {
					t.Fatalf("Setup: no connection for %s", e.Product)
				}
				// The test's token reports no grant, so a whole-grant row is
				// declared without that rule here: the refusal under test is the
				// dropped member's.
				do := func(into reflect.Type) (int32, error) {
					before := sent.Load()
					req := declare(conn, row.Name, &transport.Request{Op: e.Op(), Method: http.MethodGet, Path: "/dropped", Into: reflect.New(into).Interface()})
					req.WholeGrant = false
					_, err := conn.Do(t.Context(), req)
					return sent.Load() - before, err
				}
				for _, dropped := range row.Dropped {
					name, top := strings.CutPrefix(dropped, "/")
					for _, test := range droppedTypes(name) {
						t.Run(name+"_"+test.name, func(t *testing.T) {
							n, err := do(test.into)
							fe, ok := errors.AsType[*transport.Failure](err)
							refused := ok && fe.Code == CodeRequestInvalid && n == 0
							switch {
							case top && test.name == "nested" && refused:
								t.Errorf("an answer of %s, naming %s below the top level, = %v with none sent, want it sent", test.into, name, err)
							case (!top || test.name != "nested") && !refused:
								t.Errorf("an answer of %s = %v after %d send(s), want %s and none sent", test.into, err, n, CodeRequestInvalid)
							}
						})
					}
				}
				t.Run("a_type_naming_none", func(t *testing.T) {
					if n, err := do(reflect.TypeFor[struct {
						ID int64 `json:"id"`
					}]()); err != nil || n != 1 {
						t.Errorf("an answer naming no dropped member = %v after %d send(s), want it sent once", err, n)
					}
				})
			})
		}
	}
	if rows == 0 {
		t.Fatal("Setup: the spec table states no dropped member on any row")
	}
}

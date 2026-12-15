package connect_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cplieger/forgeapi/connect"
	"github.com/cplieger/forgeapi/connect/internal/wirefixture"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/wiregen/v3"
)

// The committed files wiregen writes for the fixture table: the document
// and the reference's HTML and Markdown pages.
const (
	fixturePath   = "testdata/openapi.gen.json"
	referenceHTML = "testdata/api-reference.html"
	referenceMD   = "testdata/api-reference.md"
)

// goldens are every file wiregen writes for the fixture table; regenerate
// them with UPDATE_GOLDEN=1 go test -run TestWireFixture .
var goldens = []string{fixturePath, referenceHTML, referenceMD}

// generate answers each of goldens as wiregen writes it for the fixture
// table.
func generate(t *testing.T) map[string][]byte {
	t.Helper()
	a, err := connect.Adapter(&connect.Connector{}, rowsFor())
	if err != nil {
		t.Fatalf("Adapter = %v", err)
	}
	tb, err := wirefixture.Table(a)
	if err != nil {
		t.Fatalf("Table = %v", err)
	}
	d, err := httpwire.Derive(tb, wirefixture.GuardCodes)
	if err != nil {
		t.Fatalf("Derive = %v", err)
	}
	dir := t.TempDir()
	at := func(golden string) string { return filepath.Join(dir, filepath.Base(golden)) }
	reg := wirefixture.Registry(d)
	if err := reg.Generate(t.Context(), wiregen.WithTSDir(dir), wiregen.WithOpenAPIFiles(at(fixturePath)),
		wiregen.WithReferenceFiles(at(referenceHTML), at(referenceMD))); err != nil {
		t.Fatalf("Generate = %v", err)
	}
	got := map[string][]byte{}
	for _, g := range goldens {
		b, err := os.ReadFile(at(g))
		if err != nil {
			t.Fatal(err)
		}
		got[g] = b
	}
	return got
}

func TestWireFixture(t *testing.T) {
	got := generate(t)
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		for _, g := range goldens {
			if err := os.WriteFile(g, got[g], 0o600); err != nil {
				t.Fatal(err)
			}
		}
		t.Fatalf("regenerated %q: review the diff and run again without UPDATE_GOLDEN", goldens)
	}
	for _, g := range goldens {
		want, err := os.ReadFile(g)
		if err != nil {
			t.Fatalf("reading %s (regenerate with UPDATE_GOLDEN=1 go test -run TestWireFixture .): %v", g, err)
		}
		if !bytes.Equal(got[g], want) {
			t.Errorf("%s is not what wiregen writes for the fixture table; regenerate with UPDATE_GOLDEN=1 go test -run TestWireFixture .", g)
		}
	}
}

// operation is one operation of the fixture document, as these tests read
// it.
type operation struct {
	RequestBody *struct {
		Content map[string]struct {
			Schema struct {
				Ref string `json:"$ref"`
			} `json:"schema"`
		} `json:"content"`
	} `json:"requestBody"`
	Responses   map[string]json.RawMessage `json:"responses"`
	OperationID string                     `json:"operationId"`
	Parameters  []parameter                `json:"parameters"`
}

type parameter struct {
	Name     string `json:"name"`
	In       string `json:"in"`
	Required bool   `json:"required"`
}

type document struct {
	Paths      map[string]map[string]operation `json:"paths"`
	Components struct {
		Schemas map[string]struct {
			Enum     []string `json:"enum"`
			Required []string `json:"required"`
		} `json:"schemas"`
	} `json:"components"`
}

func readFixture(t *testing.T) document {
	t.Helper()
	b, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatal(err)
	}
	var d document
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatalf("the fixture document = %v", err)
	}
	return d
}

func (d *document) op(t *testing.T, id string) operation {
	t.Helper()
	for _, methods := range d.Paths {
		for _, o := range methods {
			if o.OperationID == id {
				return o
			}
		}
	}
	t.Fatalf("the document has no operation %s", id)
	return operation{}
}

// TestTheDocumentTakesNoIfMatch holds the generated contract to the
// preconditions the rows take: forge.connect's ticket in its body and
// forge.delete's version as a required query key, neither an If-Match.
func TestTheDocumentTakesNoIfMatch(t *testing.T) {
	d := readFixture(t)
	for _, id := range []string{connect.RowConnect, connect.RowDelete} {
		for _, p := range d.op(t, id).Parameters {
			if p.Name == "If-Match" {
				t.Errorf("%s takes If-Match, want none", id)
			}
		}
	}
	rm := d.op(t, connect.RowDelete)
	if !slices.Contains(rm.Parameters, parameter{Name: "version", In: "query", Required: true}) {
		t.Errorf("forge.delete parameters = %+v, want a required version query key", rm.Parameters)
	}
	sv := d.op(t, connect.RowConnect)
	if sv.RequestBody == nil {
		t.Fatal("forge.connect has no request body")
	}
	ref := sv.RequestBody.Content["application/json"].Schema.Ref
	name := ref[len("#/components/schemas/"):]
	if !slices.Contains(d.Components.Schemas[name].Required, "check_ticket") {
		t.Errorf("forge.connect's body %s requires %q, want check_ticket among them", name, d.Components.Schemas[name].Required)
	}
}

// TestTheDocumentCancelsByHandle holds forge.device.cancel to its contract:
// the handle in the path, 204 with no body, and 404 for a handle the
// caller does not hold.
func TestTheDocumentCancelsByHandle(t *testing.T) {
	d := readFixture(t)
	if _, ok := d.Paths["/api/forges/devices/{handle}/cancel"]["post"]; !ok {
		t.Fatal("the document has no POST /api/forges/devices/{handle}/cancel")
	}
	op := d.op(t, connect.RowDeviceCancel)
	if !slices.Contains(op.Parameters, parameter{Name: "handle", In: "path", Required: true}) {
		t.Errorf("forge.device.cancel parameters = %+v, want the handle in the path", op.Parameters)
	}
	if op.RequestBody != nil {
		t.Error("forge.device.cancel takes a body, want none")
	}
	for _, status := range []string{"204", "404"} {
		if _, ok := op.Responses[status]; !ok {
			t.Errorf("forge.device.cancel answers no %s", status)
		}
	}
	if _, ok := op.Responses["200"]; ok {
		t.Error("forge.device.cancel answers 200, want 204 with no body")
	}
}

func TestTheDocumentClosesConnectsEnums(t *testing.T) {
	d := readFixture(t)
	for name, values := range map[string][]string{
		"Support":        connect.Support("").Values(),
		"TokenKind":      connect.TokenKind("").Values(),
		"EvidenceSource": connect.EvidenceSource("").Values(),
		"OwnerKind":      connect.OwnerKind("").Values(),
		"Family":         connect.Family("").Values(),
		"Product":        connect.Product("").Values(),
		"DeviceStatus":   connect.DeviceStatus("").Values(),
	} {
		if got := d.Components.Schemas[name].Enum; !slices.Equal(got, values) {
			t.Errorf("components.schemas.%s.enum = %q, want %q", name, got, values)
		}
	}
}

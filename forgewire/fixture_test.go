package forgewire_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cplieger/forgeapi/forgewire"
	"github.com/cplieger/forgeapi/forgewire/internal/wirefixture"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/wiregen/v3"
)

// fixturePath is the committed document wiregen writes for the fixture
// table; regenerate it with UPDATE_GOLDEN=1 go test -run TestWireFixture .
const fixturePath = "testdata/openapi.gen.json"

// generate answers the document wiregen writes for the fixture table.
func generate(t *testing.T) []byte {
	t.Helper()
	a, err := forgewire.Adapter(&forgewire.Connector{}, rowsFor())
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
	doc := filepath.Join(dir, "openapi.gen.json")
	reg := wirefixture.Registry(d)
	// Generate refuses a Table without reference files; forgewire serves no
	// reference, so the pages stay in the temp dir and only the document is golden.
	if err := reg.Generate(t.Context(), wiregen.WithTSDir(dir), wiregen.WithOpenAPIFiles(doc),
		wiregen.WithReferenceFiles(filepath.Join(dir, "api-reference.html"), filepath.Join(dir, "api-reference.md"))); err != nil {
		t.Fatalf("Generate = %v", err)
	}
	got, err := os.ReadFile(doc)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestWireFixture(t *testing.T) {
	got := generate(t)
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(fixturePath, got, 0o600); err != nil {
			t.Fatal(err)
		}
		t.Fatalf("regenerated %s: review the diff and run again without UPDATE_GOLDEN", fixturePath)
	}
	want, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("reading %s (regenerate with UPDATE_GOLDEN=1 go test -run TestWireFixture .): %v", fixturePath, err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s is not what wiregen writes for the fixture table; regenerate with UPDATE_GOLDEN=1 go test -run TestWireFixture .", fixturePath)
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
			Open     []string `json:"x-extensible-enum"`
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
	for _, id := range []string{forgewire.RowConnect, forgewire.RowDelete} {
		for _, p := range d.op(t, id).Parameters {
			if p.Name == "If-Match" {
				t.Errorf("%s takes If-Match, want none", id)
			}
		}
	}
	rm := d.op(t, forgewire.RowDelete)
	if !slices.Contains(rm.Parameters, parameter{Name: "version", In: "query", Required: true}) {
		t.Errorf("forge.delete parameters = %+v, want a required version query key", rm.Parameters)
	}
	sv := d.op(t, forgewire.RowConnect)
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
	op := d.op(t, forgewire.RowDeviceCancel)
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

// The document closes the lists a page decides by, and leaves open those that
// only name something.
func TestTheDocumentStatesEachListOfWords(t *testing.T) {
	d := readFixture(t)
	closed := map[string][]string{
		"Support":      forgewire.Support("").Values(),
		"OwnerKind":    forgewire.OwnerKind("").Values(),
		"Family":       forgewire.Family("").Values(),
		"DeviceStatus": forgewire.DeviceStatus("").Values(),
	}
	open := map[string][]string{
		"TokenKind":      forgewire.TokenKind("").Values(),
		"EvidenceSource": forgewire.EvidenceSource("").Values(),
		"Product":        forgewire.Product("").Values(),
	}
	for name, values := range closed {
		if got := d.Components.Schemas[name]; !slices.Equal(got.Enum, values) || got.Open != nil {
			t.Errorf("components.schemas.%s = %q and open %q, want %q and nothing open", name, got.Enum, got.Open, values)
		}
	}
	for name, values := range open {
		if got := d.Components.Schemas[name]; !slices.Equal(got.Open, values) || got.Enum != nil {
			t.Errorf("components.schemas.%s = closed %q and open %q, want %q and nothing closed", name, got.Enum, got.Open, values)
		}
	}
}

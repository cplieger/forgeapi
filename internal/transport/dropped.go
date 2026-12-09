package transport

import (
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/cplieger/forgeapi/v4/internal/codes"
)

// members is what an answer type can fill as [decode]'s encoding/json matches
// a member: every name at any depth, or any name at all.
type members struct {
	names []string
	open  bool
}

// walked caches each answer type's [members] by type; a row's verdict is
// taken against its own dropped names on every request.
var walked sync.Map

var (
	unmarshalerType = reflect.TypeFor[json.Unmarshaler]()
	// timeType is the one json.Unmarshaler an answer type may hold on a row
	// with dropped members: its UnmarshalJSON takes a JSON string or null
	// alone, so it reads no member name. Every other one is handed its
	// whole value and refuses.
	timeType = reflect.TypeFor[time.Time]()
)

// readsDropped refuses a request whose answer type can fill a member name its
// row drops ([droppedRead]).
func (c *Conn) readsDropped(req *Request) *Failure {
	if why := droppedRead(&req.Row, req.Into); why != "" {
		return c.fail(req.Op, codes.RequestInvalid, codes.KindUnknown, 0, own(why))
	}
	return nil
}

// readsDroppedError is [Decode]'s refusal of a destination that can fill a
// member name its row drops, decoding nothing.
type readsDroppedError struct{ why string }

func (e *readsDroppedError) Error() string { return e.why }

// droppedRead is why v's type can fill a member name row drops, empty where it
// can fill none: by encoding/json's case-folding match, at any depth, or as
// any name a map, an interface or a [json.Unmarshaler] takes.
func droppedRead(row *Row, v any) string {
	if v == nil || len(row.Dropped) == 0 {
		return ""
	}
	t := reflect.TypeOf(v)
	m, ok := walked.Load(t)
	if !ok {
		m, _ = walked.LoadOrStore(t, walk(t))
	}
	fills, _ := m.(*members)
	for _, dropped := range row.Dropped {
		if fills.open {
			return "the request's answer type " + t.String() + " can read any member, and its row drops " + dropped
		}
		for _, name := range fills.names {
			if strings.EqualFold(name, dropped) {
				return "the request's answer type " + t.String() + " can read " + dropped + ", which its row drops"
			}
		}
	}
	return ""
}

// walk is the members type t can fill.
func walk(t reflect.Type) *members {
	w := &walker{seen: map[reflect.Type]bool{}}
	w.visit(t)
	return &w.members
}

// walker gathers the members of one answer type, each type it reaches once.
type walker struct {
	seen map[reflect.Type]bool
	members
}

func (w *walker) visit(t reflect.Type) {
	if w.open || w.seen[t] {
		return
	}
	w.seen[t] = true
	if t.Kind() != reflect.Pointer && t != timeType && reflect.PointerTo(t).Implements(unmarshalerType) {
		w.open = true
		return
	}
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array:
		w.visit(t.Elem())
	case reflect.Map, reflect.Interface:
		w.open = true
	case reflect.Struct:
		for f := range t.Fields() {
			if name, ok := memberName(&f); ok {
				w.names = append(w.names, name)
			}
			if f.IsExported() || promoted(&f) {
				w.visit(f.Type)
			}
		}
	}
}

// memberName is the name encoding/json gives struct field f, false where it
// takes none: an unexported field, one tagged "-", or an untagged embedded
// struct, whose fields are promoted to its own level.
func memberName(f *reflect.StructField) (string, bool) {
	tag := f.Tag.Get("json")
	if tag == "-" {
		return "", false
	}
	name, _, _ := strings.Cut(tag, ",")
	if !validTag(name) {
		name = ""
	}
	switch {
	case promoted(f) && name == "":
		return "", false
	case !f.IsExported() && !promoted(f):
		return "", false
	case name == "":
		return f.Name, true
	}
	return name, true
}

// promoted reports an embedded struct or pointer to one, whose exported
// fields encoding/json reads even where the embedded type is unexported.
func promoted(f *reflect.StructField) bool {
	t := f.Type
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return f.Anonymous && t.Kind() == reflect.Struct
}

// validTag is encoding/json's test of a tag name; it uses the field's own
// name in place of one it fails.
func validTag(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		switch {
		case strings.ContainsRune("!#$%&()*+-./:;<=>?@[]^_{|}~ ", c):
		case !unicode.IsLetter(c) && !unicode.IsDigit(c):
			return false
		}
	}
	return true
}

package transport

import (
	"cmp"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

// members is what an answer type can fill as [decode]'s encoding/json matches
// a member: every name at any depth, or any name at all.
type members struct {
	names []member
	open  bool
}

// member is one name an answer type can fill; strict is a name its tag's
// case:strict option matches in its own case alone.
type member struct {
	name   string
	strict bool
}

func (m member) fills(dropped string) bool {
	if m.strict {
		return m.name == dropped
	}
	return strings.EqualFold(m.name, dropped)
}

// walked and rooted cache each answer type's [members] by type, at any depth
// and at its top level; a row's verdict is taken against its own dropped
// names on every request.
var walked, rooted sync.Map

var (
	// readerTypes are the methods the decoder hands a value's whole text,
	// every member name in it included: v1's, and the v2 engine's that
	// encoding/json runs on (https://pkg.go.dev/encoding/json/v2#UnmarshalerFrom).
	readerTypes = []reflect.Type{reflect.TypeFor[json.Unmarshaler](), reflect.TypeFor[jsonv2.UnmarshalerFrom]()}
	// timeType is the one such reader an answer type may hold on a row with
	// dropped members: its UnmarshalJSON takes a JSON string or null alone,
	// so it reads no member name.
	timeType          = reflect.TypeFor[time.Time]()
	jsontextValueType = reflect.TypeFor[jsontext.Value]()
)

// readsDropped refuses a request whose answer type can fill a member name its
// row drops ([droppedRead]).
func (c *Conn) readsDropped(req *Request) *Failure {
	if why := droppedRead(&req.Row, req.Into); why != "" {
		return c.fail(req.Op, codes.RequestInvalid, codes.KindUnknown, 0, own(why))
	}
	return nil
}

// RefuseDropped is the local refusal, before any request, of an answer type
// v that can fill a member name row drops, nil where it can fill none, for a
// caller that decodes an answer itself.
func RefuseDropped(op string, row *Row, v any) *Failure {
	why := droppedRead(row, v)
	if why == "" {
		return nil
	}
	fe := local(codes.RequestInvalid, "")
	fe.Op, fe.Message = op, own(why)
	return fe
}

// readsDroppedError is [Decode]'s refusal of a destination that can fill a
// member name its row drops, decoding nothing.
type readsDroppedError struct{ why string }

func (e *readsDroppedError) Error() string { return e.why }

// droppedRead is why v's type can fill a member name row drops, empty where it
// can fill none: by encoding/json's case-folding match, at any depth, or as
// any name a map, an interface or a method in [readerTypes] takes. A name
// starting "/" is a member of the answer's top-level object alone (RFC 6901),
// which only the type's own members fill, so a map below them reads none.
func droppedRead(row *Row, v any) string {
	if v == nil || len(row.Dropped) == 0 {
		return ""
	}
	t := reflect.TypeOf(v)
	for _, dropped := range row.Dropped {
		fills := membersOf(&walked, t, walk)
		if top, ok := strings.CutPrefix(dropped, "/"); ok {
			dropped, fills = top, membersOf(&rooted, t, ownMembers)
		}
		if fills.open {
			return "the request's answer type " + shape(t) + " can read any member, and its row drops " + dropped
		}
		for _, name := range fills.names {
			if name.fills(dropped) {
				return "the request's answer type " + shape(t) + " can read " + dropped + ", which its row drops"
			}
		}
	}
	return ""
}

// membersOf is t's members as find gathers them, held in cache.
func membersOf(cache *sync.Map, t reflect.Type, find func(reflect.Type) *members) *members {
	m, ok := cache.Load(t)
	if !ok {
		m, _ = cache.LoadOrStore(t, find(t))
	}
	fills, _ := m.(*members)
	return fills
}

// ownMembers is the members type t fills of the object it decodes itself,
// none below them.
func ownMembers(t reflect.Type) *members {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch {
	case t != timeType && slices.ContainsFunc(readerTypes, reflect.PointerTo(t).Implements),
		t.Kind() == reflect.Map, t.Kind() == reflect.Interface:
		return &members{open: true}
	case t.Kind() != reflect.Struct:
		return &members{}
	}
	fields, open := fieldsOf(t)
	m := &members{open: open}
	for _, f := range fields {
		m.names = append(m.names, f.member)
	}
	return m
}

// shape is t's name with no struct tag in it, since a tag is text no refusal
// repeats.
func shape(t reflect.Type) string {
	if t.Name() != "" {
		name, _, _ := strings.Cut(t.String(), "[")
		return name
	}
	switch t.Kind() {
	case reflect.Pointer:
		return "*" + shape(t.Elem())
	case reflect.Slice:
		return "[]" + shape(t.Elem())
	case reflect.Array:
		return "[" + strconv.Itoa(t.Len()) + "]" + shape(t.Elem())
	case reflect.Map:
		return "map[" + shape(t.Key()) + "]" + shape(t.Elem())
	case reflect.Struct:
		return "struct {...}"
	case reflect.Interface:
		if t.NumMethod() == 0 {
			return "interface {}"
		}
		return "interface {...}"
	default:
		return t.Kind().String()
	}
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
	if t.Kind() != reflect.Pointer && t != timeType && slices.ContainsFunc(readerTypes, reflect.PointerTo(t).Implements) {
		w.open = true
		return
	}
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array:
		w.visit(t.Elem())
	case reflect.Map, reflect.Interface:
		w.open = true
	case reflect.Struct:
		fields, open := fieldsOf(t)
		w.open = w.open || open
		for _, f := range fields {
			w.names = append(w.names, f.member)
			w.visit(f.typ)
		}
	default:
	}
}

// field is one member struct decoding fills, at the embedding depth that
// promotes it.
type field struct {
	typ reflect.Type
	member
	depth int
	named bool
}

// fieldsOf is each member encoding/json's v2 engine fills of struct t, and
// open where an embedded map or [jsontext.Value] takes any name: a name two
// fields share at one depth fills neither unless one alone is named by its
// tag (makeStructFields,
// https://github.com/golang/go/blob/go1.27.5/src/encoding/json/v2/fields.go).
func fieldsOf(t reflect.Type) (dominant []field, open bool) {
	queue := []level{{t: t, children: true}}
	seen := map[reflect.Type]bool{t: true}
	var all []field
	for i := 0; i < len(queue); i++ {
		at := queue[i]
		for sf := range at.t.Fields() {
			f, inner, kind := classify(&sf)
			switch kind {
			case aMember:
				f.depth = at.depth
				all = append(all, f)
			case aStruct:
				if at.children {
					queue = append(queue, level{t: inner, depth: at.depth + 1, children: !seen[inner]})
				}
				seen[inner] = true
			case anyName:
				open = true
			case nothing:
			}
		}
	}
	return dominantOf(all), open
}

// level is one struct fieldsOf reads, at the embedding depth it sits at;
// children is false for a struct already met, whose embeds are not followed.
type level struct {
	t        reflect.Type
	depth    int
	children bool
}

// fieldKind is what a struct field adds to its struct's members.
type fieldKind int

const (
	nothing fieldKind = iota
	aMember
	aStruct
	anyName
)

// classify is what field sf adds: a member, an embedded struct whose fields
// are promoted (inner), any name for an embedded map or [jsontext.Value], or
// nothing.
func classify(sf *reflect.StructField) (f field, inner reflect.Type, kind fieldKind) {
	tag, ok := tagOf(sf)
	if !ok {
		return field{}, nil, nothing
	}
	inner = sf.Type
	if inner.Kind() == reflect.Pointer && inner.Name() == "" {
		inner = inner.Elem()
	}
	embed := !tag.named && (tag.embed || (sf.Anonymous && inner.Kind() == reflect.Struct))
	switch {
	case embed && inner.Kind() == reflect.Struct:
		return field{}, inner, aStruct
	case embed && !sf.IsExported():
		return field{}, nil, nothing
	case embed && (inner.Kind() == reflect.Map || inner == jsontextValueType):
		return field{}, nil, anyName
	}
	return field{typ: sf.Type, name: tag.name, strict: tag.strict, named: tag.named}, nil, aMember
}

// dominantOf keeps, of each name, the one field at the shallowest depth, or
// the one named by its tag there, and none where two tie.
func dominantOf(all []field) []field {
	slices.SortStableFunc(all, func(x, y field) int {
		return cmp.Or(strings.Compare(x.name, y.name), cmp.Compare(x.depth, y.depth), boolOrder(!x.named, !y.named))
	})
	var dominant []field
	for len(all) > 0 {
		n := 1
		for n < len(all) && all[n].name == all[0].name {
			n++
		}
		group := all[:n]
		all = all[n:]
		if len(group) > 1 && group[0].depth == group[1].depth && group[0].named == group[1].named {
			continue
		}
		dominant = append(dominant, group[0])
	}
	return dominant
}

// boolOrder orders false before true.
func boolOrder(x, y bool) int {
	switch {
	case x == y:
		return 0
	case x:
		return 1
	}
	return -1
}

// fieldTag is what encoding/json reads of a struct field's json tag.
type fieldTag struct {
	name   string
	named  bool
	strict bool
	embed  bool
}

// tagOf is f's [fieldTag] as the v2 engine parses it (parseFieldOptions in
// the same file as [fieldsOf]'s source), false for a field it never fills:
// one tagged "-", or one unexported and not embedded.
func tagOf(f *reflect.StructField) (fieldTag, bool) {
	raw := f.Tag.Get("json")
	if raw == "-" || (!f.IsExported() && !f.Anonymous) {
		return fieldTag{}, false
	}
	out := fieldTag{name: f.Name}
	name, n, named := tagName(raw)
	if named {
		out.name, out.named = name, true
	}
	for opt := range strings.SplitSeq(raw[n:], ",") {
		switch opt {
		case "embed":
			out.embed = true
		case "case:strict":
			out.strict = true
		}
	}
	return out, true
}

// tagName is the member name a json tag gives, and the length of tag it
// takes: up to a comma, or an identifier where a quote or a backslash comes
// first, and none where the tag starts with one.
func tagName(tag string) (name string, n int, named bool) {
	if tag == "" || tag[0] == ',' {
		return "", 0, false
	}
	cut := strings.IndexAny(tag, ",\\'\"`")
	switch {
	case cut < 0:
		return tag, len(tag), true
	case tag[cut] == ',':
		return tag[:cut], cut, true
	}
	if r, _ := utf8.DecodeRuneInString(tag); r == '_' || unicode.IsLetter(r) {
		m := len(tag) - len(strings.TrimLeftFunc(tag, func(r rune) bool {
			return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r)
		}))
		return tag[:m], m, true
	}
	if i := strings.IndexByte(tag, ','); i >= 0 {
		return "", i, false
	}
	return "", len(tag), false
}

// Package wirefixture is the table connect's tests serve: connect's rows
// over a consumer connection type, from which wiregen writes the fixture
// document.
package wirefixture

import (
	"net/http"

	"github.com/cplieger/forgeapi/connect"
	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/wiregen/v3"
)

// URL is a forge base in a fixture connection.
type URL string

// Bytes bounds a URL.
func (URL) Bytes() (lo, hi int) { return 1, 2048 }

// Note is a fixture setting, stored with the connection.
type Note string

// Bytes bounds a Note.
func (Note) Bytes() (lo, hi int) { return 0, 256 }

// Conn is the fixture consumer's connection: its web base, family, whether
// it keeps the saved token, and one setting.
type Conn struct {
	WebBaseURL URL            `json:"web_base_url"`
	Family     connect.Family `json:"family"`
	Note       Note           `json:"note,omitempty"`
	KeepToken  bool           `json:"keep_token,omitempty"`
}

// The fixture's schemes: a session and an API key, each in a header, so no
// cookie scheme asks for a cross-origin check.
const (
	SessionScheme = "session"
	KeyScheme     = "key"
)

// Access is the fixture's one access: a session or a key holding the admin
// scope.
var Access = httpwire.Access{Class: httpwire.Scoped, Scope: "admin", Schemes: []string{SessionScheme, KeyScheme}}

// codeAuthRequired is the fixture guard's one refusal.
const codeAuthRequired errcode.Code = "auth_required"

// Table answers the fixture table, mounting every row of a.
func Table(a *httpwire.Adapter) (*httpwire.Table, error) {
	c, err := httpwire.NewCatalog(map[errcode.Code]httpwire.Spec{
		codeAuthRequired: {Status: http.StatusUnauthorized, Remediation: "Sign in, then resend the request.", NoEffect: true, PreLookup: true},
	})
	if err != nil {
		return nil, err
	}
	return &httpwire.Table{
		Catalog: c,
		Prefix:  "/api",
		Schemes: []httpwire.Scheme{
			{Name: SessionScheme, Kind: httpwire.SchemeAPIKeyHeader, Param: "X-Session"},
			{Name: KeyScheme, Kind: httpwire.SchemeAPIKeyHeader, Param: "X-Key"},
		},
		Adapters: []httpwire.AdapterUse{{Adapter: a, Mount: []string{
			connect.RowDetect, connect.RowCheck, connect.RowConnect, connect.RowDelete, connect.RowDeviceBegin, connect.RowDeviceRead,
			connect.RowDeviceCancel,
		}}},
	}, nil
}

// GuardCodes are the fixture guard's codes.
func GuardCodes(a httpwire.Access) []errcode.Code {
	if a.Class == httpwire.Public {
		return nil
	}
	return []errcode.Code{codeAuthRequired}
}

// Registry answers the wiregen registry of d, connect's enums registered.
func Registry(d *httpwire.Table) wiregen.Registry {
	return wiregen.Registry{
		Table: d,
		Enums: []wiregen.EnumRef{
			wiregen.StringEnum[connect.Support](), wiregen.StringEnum[connect.TokenKind](),
			wiregen.StringEnum[connect.EvidenceSource](), wiregen.StringEnum[connect.OwnerKind](),
			wiregen.StringEnum[connect.Family](), wiregen.StringEnum[connect.Product](),
			wiregen.StringEnum[connect.DeviceStatus](),
		},
		OpenAPI: wiregen.OpenAPIInfo{Title: "connect fixture", Version: "1"},
	}
}

// Package wirefixture is the table forgewire's tests serve: forgewire's rows
// over a consumer connection type, from which wiregen writes the fixture
// document.
package wirefixture

import (
	"net/http"

	"github.com/cplieger/forgeapi/forgewire"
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
	WebBaseURL URL              `json:"web_base_url"`
	Family     forgewire.Family `json:"family"`
	Note       Note             `json:"note,omitempty"`
	KeepToken  bool             `json:"keep_token,omitempty"`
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

// The fixture guard's refusals: a request with no credential, and the
// step-up a person action asks for, which only a 403 may carry after admission.
const (
	CodeSignIn errcode.Code = "auth_required"
	CodeStepUp errcode.Code = "auth_recent_auth_required"
	// CodeNameTaken is the fixture consumer's own refusal of a save.
	CodeNameTaken errcode.Code = "name_taken"
)

// Table answers the fixture table, mounting every row of a.
func Table(a *httpwire.Adapter) (*httpwire.Table, error) {
	c, err := httpwire.NewCatalog(map[errcode.Code]httpwire.Spec{
		CodeSignIn:    {Status: http.StatusUnauthorized, Remediation: "Sign in, then resend the request.", NoEffect: true, PreLookup: true},
		CodeNameTaken: {Status: http.StatusConflict, Remediation: "Choose another name, then save again.", NoEffect: true},
		CodeStepUp:    {Status: http.StatusForbidden, Remediation: "Sign in again, then resend the request.", NoEffect: true, PreLookup: true},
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
			forgewire.RowDetect, forgewire.RowCheck, forgewire.RowConnect, forgewire.RowDelete, forgewire.RowDeviceBegin, forgewire.RowDeviceRead,
			forgewire.RowDeviceCancel,
		}}},
	}, nil
}

// GuardCodes are the fixture guard's codes: none on a public row, the
// step-up only on the access of a person action that asks for it.
func GuardCodes(a httpwire.Access) []errcode.Code {
	switch {
	case a.Class == httpwire.Public:
		return nil
	case a.RecentAuth != 0:
		return []errcode.Code{CodeSignIn, CodeStepUp}
	}
	return []errcode.Code{CodeSignIn}
}

// Registry answers the wiregen registry of d, forgewire's enums registered.
func Registry(d *httpwire.Table) wiregen.Registry {
	return wiregen.Registry{
		Table: d,
		Enums: []wiregen.EnumRef{
			wiregen.StringEnum[forgewire.Support](), wiregen.StringEnum[forgewire.TokenKind](),
			wiregen.StringEnum[forgewire.EvidenceSource](), wiregen.StringEnum[forgewire.OwnerKind](),
			wiregen.StringEnum[forgewire.Family](), wiregen.StringEnum[forgewire.Product](),
			wiregen.StringEnum[forgewire.DeviceStatus](),
		},
		OpenAPI: wiregen.OpenAPIInfo{Title: "forgewire fixture", Version: "1"},
	}
}

package connect

import (
	"context"
	"encoding/json"

	"github.com/cplieger/forgeapi/v3"
)

// Check is one forge-specific fact a consumer adds to the account check, built
// from an extension package by the consumer's composition root.
type Check struct {
	// Run answers the fact's value, or nil, nil where it does not apply to this
	// connection. Its error is answered as the check's own refusal.
	Run func(ctx context.Context, c *forgeapi.Client, caps Caps) (any, error)
	// Name is the check's name in the check's answer, such as "app_access".
	Name string
}

// CheckAnswer is one non-nil [Check] value, JSON-encoded by connect.
type CheckAnswer struct {
	Check string          `json:"check"`
	Value json.RawMessage `json:"value"`
}

// Checked is what a check found, as the consumer receives it in Go.
type Checked struct {
	Checks []CheckAnswer
	Caps   Caps
}

// CheckResult is the check's wire answer. It is built from [Checked] through
// GrantCaps' accessors, because GrantCaps keeps its verdicts unexported and
// encoding it directly would write an empty object.
type CheckResult struct {
	// Reach is the probed owner's entry; absent where nothing was probed.
	Reach  *SupportEntry    `json:"reach,omitempty"`
	Ticket string           `json:"check_ticket"`
	Owners []forgeapi.Owner `json:"owners"`
	// Grant holds one entry per forgeapi.GrantCapabilities key, in its order.
	Grant []SupportEntry `json:"grant"`
	// Permissions holds one entry per probed permission, in request order.
	Permissions   []SupportEntry     `json:"permissions"`
	Checks        []CheckAnswer      `json:"checks"`
	Credential    forgeapi.TokenKind `json:"credential"`
	OwnersPartial bool               `json:"owners_partial"`
}

// SupportEntry is one verdict: a grant key, the probed owner's login or a
// permission, with its support and the evidence for it.
type SupportEntry struct {
	Key      string            `json:"key"`
	Evidence forgeapi.Evidence `json:"evidence"`
	Support  forgeapi.Support  `json:"support"`
}

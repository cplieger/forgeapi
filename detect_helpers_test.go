package forgeapi

import "context"

// detect sends Open's detection read on c's driver, as the walk does, and
// answers what [Client.Caps] then holds; a failed read answers the read's own
// partial scope beside its error.
func detect(ctx context.Context, c *Client) (ConnectionCaps, error) {
	caps, err := c.d.connectionCaps(ctx)
	if err != nil {
		return caps, errOf(err)
	}
	return c.Caps(), nil
}

// verdictOf is a support answer's first result, for an assertion on it alone.
func verdictOf[T any](v T, _ Evidence) T { return v }

// evidenceOf is a support answer's second result.
func evidenceOf[T any](_ T, ev Evidence) Evidence { return ev }

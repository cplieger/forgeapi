package families_test

import (
	"context"

	"github.com/cplieger/forgeapi/v4"
	"github.com/cplieger/forgeapi/v4/families"
)

// Open's signature is pinned here rather than only reviewed, because its return
// type is the whole of what the factory promises: widening it past the
// intersection would promise a role that depends on which family answered, and
// narrowing it would take one away.
var _ func(context.Context, forgeapi.Connection, ...forgeapi.Option) (forgeapi.Core, forgeapi.Family, error) = families.Open

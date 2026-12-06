// Package link carries the root's conversions to the module's packages the
// root imports, which cannot import it back.
package link

import "github.com/cplieger/forgeapi/v4/internal/transport"

// ErrorOf turns a transport failure into the root's error: nil for nil, else
// a *forgeapi.Error. The root sets it at init.
var ErrorOf func(*transport.Failure) error

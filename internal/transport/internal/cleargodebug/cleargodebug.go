// Package cleargodebug clears GODEBUG in its initializer when
// FORGEAPI_TEST_CLEAR_GODEBUG is 1: a transport test imports it to start a
// process whose HTTP/2 package latched GODEBUG before the transport's own
// initializer could read it.
package cleargodebug

import (
	// Initialized first, so Go's HTTP/2 package latches GODEBUG before this
	// package clears it.
	_ "net/http"
	"os"
)

func init() {
	if os.Getenv("FORGEAPI_TEST_CLEAR_GODEBUG") == "1" {
		_ = os.Unsetenv("GODEBUG")
	}
}

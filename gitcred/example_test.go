package gitcred_test

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/gitcred"
)

// ExampleHelper is the half of git's credential helper that runs inside the
// app: conn is a connection of a socket only the app's own user can open, on
// which the program git starts sends git's operation, then git's standard
// input, and copies what comes back to git. sources answers the source of
// every connection the app holds.
//
// The example carries no Output comment, so the toolchain compiles it and
// does not run it.
func ExampleHelper() {
	var (
		conn    net.Conn
		sources func(ctx context.Context) ([]*creds.StoredSource, error)
	)
	h := gitcred.New(sources)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var action string
	if _, err := fmt.Fscanln(conn, &action); err != nil {
		fmt.Println(err)
		return
	}
	if err := h.Serve(ctx, action, conn, conn, conn); err != nil {
		fmt.Println(err)
	}
}

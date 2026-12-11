package gitcred_test

import (
	"context"
	"fmt"
	"os"

	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/gitcred"
	"github.com/cplieger/go/sealed/v2"
)

// ExampleHelper is a consumer's git-credential subcommand: git runs it with
// its operation as the first argument and the attribute block on stdin. It
// reads the store the consumer's running server writes, and writes nothing.
//
// The example carries no Output comment, so the toolchain compiles it and
// does not run it.
func ExampleHelper() {
	ctx := context.Background()
	if len(os.Args) < 2 {
		return
	}

	keys, err := sealed.OpenKeyFile(ctx, "/var/lib/example/keys/sealing.key")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	defer keys.Close()
	reader, err := creds.OpenFileStoreReadOnly("/var/lib/example/credentials", creds.WithSealer(keys.Sealer()))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	defer reader.Close()

	h := gitcred.New(reader)
	if err := h.Serve(ctx, os.Args[1], os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
}

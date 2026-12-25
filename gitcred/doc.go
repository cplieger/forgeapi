// Package gitcred runs git against a connected forge: it builds the git
// command, answers git's credential-helper protocol with the connection's
// token, and redacts credentials from what git writes.
//
// [Command] builds a hardened git command whose only credential helper is
// the consumer's own [HelperRef], which [NewHelperRef] builds from the app
// binary's helper subcommand. That subcommand answers git through a
// [Helper]: [New] reads a credential directory another process writes, which
// it opens with [creds.OpenFileStoreReadOnly], and [NewTokenHelper] serves one
// connection with the token a creds source acquires. It hands [Helper.Serve]
// git's operation argument and its standard streams. The token reaches git
// through that protocol alone, never its arguments or environment.
// [Redact] is the boundary git's output crosses before a log or a person
// reads it.
//
// Where a connection is saved under a path (https://host/gitlab), git must
// send the repository's path, which it does under credential.useHttpPath for
// that origin. A non-ASCII host matches nothing: use its punycode form
// (xn--bcher-kva.example). A helper hands out the access token alone, never
// the refresh token, and never renews or writes anything: the process holding
// the store's writer or the source does.
package gitcred

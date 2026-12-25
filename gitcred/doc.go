// Package gitcred answers git's credential-helper protocol from a credential
// directory another process writes, so a git operation against a connected
// forge authenticates with that connection's token.
//
// It is the protocol and the matching alone. Registering the helper in git's
// configuration, the command line git runs it with, and where the directory
// lives are the consumer's: its helper subcommand opens the directory with
// [creds.OpenFileStoreReadOnly] and hands [Helper.Serve] git's operation
// argument and its standard streams. Where a connection is saved under a path
// (https://host/gitlab), git must send the repository's path, which it does
// under credential.useHttpPath for that origin. A non-ASCII host matches
// nothing: use its punycode form (xn--bcher-kva.example).
//
// The helper hands out the access token alone, never the refresh token, and
// never renews or writes anything: the process holding the store's writer does.
package gitcred

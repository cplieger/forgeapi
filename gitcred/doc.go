// Package gitcred answers git's credential-helper protocol from the connections
// an app holds, so a git operation against a connected forge authenticates
// with that connection's token.
//
// It is the protocol and the matching alone, and it runs in the process that
// holds the app's [creds.Custody], since that process alone may refresh a
// token. Git starts a program of its own for each request: the consumer
// registers it in git's configuration, and it passes git's operation argument
// and its standard streams to the running app, for example over a socket only
// the same user can open, where [Helper.Serve] answers them. Where a connection
// is saved under a path (https://host/gitlab), git must send the repository's
// path, which it does under credential.useHttpPath for that origin. A non-ASCII
// host matches nothing: use its punycode form (xn--bcher-kva.example).
//
// The helper hands out the access token alone, never the refresh token.
package gitcred

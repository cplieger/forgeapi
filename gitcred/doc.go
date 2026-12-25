// Package gitcred answers git's credential-helper protocol, so that a git
// command against a connected site signs in with that connection's token.
//
// git starts the helper as a program of its own for every command. The app
// writes that small program: it hands [Serve] git's operation argument, its
// standard streams and a function that asks the running app. The app decides
// for each address whether it has a credential for it. Only the app holds and
// renews credentials; the helper keeps none.
//
// git sends the path of the repository only under credential.useHttpPath.
// Set it where one host serves connections with different rights.
package gitcred

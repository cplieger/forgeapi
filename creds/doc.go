// Package creds holds the credentials an app keeps for its connections, each a
// [Record], and the credential sources whose token rotates inside one client's
// life. The app keeps a record in its own store, through a [Keeper] of two
// functions, and a [Custody] refreshes it there. A client opened on one of its
// sources keeps sending under the identity that source vouches, through each
// new token, and ends at another identity with [forgeapi.CodeReconnectRequired].
package creds

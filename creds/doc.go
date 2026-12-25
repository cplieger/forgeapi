// Package creds holds stored credentials, each a [Record] with the
// consumer's [Settings] for its connection, and the credential sources whose
// token rotates inside one client's life. A client opened on one of its
// sources keeps sending under the identity that source vouches, through each
// new token, and ends at another identity with [forgeapi.CodeReconnectRequired].
package creds

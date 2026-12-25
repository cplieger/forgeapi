// Package connect is the server half of connecting a forge account: product
// detection, device sign-in, the account check, and the conditional save and
// remove of the connection's [creds.Record]. It serves GitHub, GitLab, Gitea
// and Forgejo alike through forgeapi's base operations; a forge-specific fact
// reaches the check through a consumer's own [Check]. [Adapter] serves it as
// httpwire rows.
//
// A restore of the consumer's whole state is followed by reconnecting each
// connection it brings back.
package connect

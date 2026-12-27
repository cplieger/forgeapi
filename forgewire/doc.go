// Package forgewire is the server half of connecting a forge account: product
// detection, device sign-in, the account check, and the save and removal of a
// connection, which the consumer does in its own store. It serves GitHub, GitLab, Gitea
// and Forgejo alike through forgeapi's base operations; a forge-specific fact
// reaches the check through a consumer's own [Check]. [Adapter] serves it as
// httpwire rows.
package forgewire

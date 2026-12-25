# Upgrading

## The seven rows on httpwire are gone, and calls on api take their place

connect was seven [httpwire](https://pkg.go.dev/github.com/cplieger/go/httpwire) rows to detect a site, check a credential and save, remove or sign in a connection. It is now eight calls on [`api`](https://pkg.go.dev/github.com/cplieger/go/api) with which a person gives the app a GitHub App of their own. Nothing of the old package is left: `Connector`, `Adapter`, `Draft` and the check ticket have no successor.

1. An app that uses the old rows stays on `connect/v1.0.0-dev.51` or an older tag.
2. To move, write the calls that save and remove a connection in your app, over `forgeapi.Open` and `creds.StoredSource`. `forgeapi`'s own guide to moving names the steps for a stored sign-in.
3. For GitHub, add `connect.Calls`, as the README shows.

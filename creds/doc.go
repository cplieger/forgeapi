// Package creds holds the credentials that change while an app runs: a
// person's sign-in at a site, which is refreshed every few hours, and the
// short tokens of a GitHub App.
//
//   - [DeviceGrant] signs a person in by a code they type at the site.
//   - [StoredSource] serves and refreshes such a sign-in. The app keeps the
//     [Record] in its own store, behind the two functions of a [Keep].
//   - [AppSource] mints the tokens of a GitHub App installation from the App's
//     key and stores nothing.
//
// A client opened on a source keeps working through every new token of it.
package creds

// Package forgeapi is one client for GitHub, GitLab, Gitea and Forgejo: [Open]
// answers a [Client] for a connection, and every shared operation is a method
// on it. The guides are at https://github.com/cplieger/forgeapi#documentation.
//
// Every operation in this package answers nil, a
// [*Error], or an unchanged context.Canceled or context.DeadlineExceeded. Recover
// the pointer form with errors.As and branch on [Error.Code] and [Error.Kind],
// never on [Error.Message]. [Error] wraps only [Error.Refusal]. Every enumeration's
// zero value is its unknown member, except MergeIntent's.
//
// A [Client] method's doc ends with a "Per forge:" block generated from one table:
// per product, the route, its request price and the capability that can refuse
// it, then each field the product departs on or that no measurement has read.
//
//go:generate go test -count=1 -run TestGeneratedFilesAreCurrent ./internal/gen -update
package forgeapi

package spec

const pkgGiteaActions = "gitea/actions"

// The first releases serving a Gitea-family run write: Gitea's whole-run
// re-run from 1.26 and its approval from 28 (routers/api/v1/api.go at
// v1.26.0 and v28.0.0, absent at v1.25.0 and v1.27.3), Forgejo's re-run
// from 17.
const (
	floorGiteaRerun   = "1.26"
	floorGiteaApprove = "28"
	floorForgejoRerun = "17"
)

// giteaFamily is a Gitea-family extension operation's four entries: gitea
// on Gitea, forgejo on Forgejo where it is not nil, and the operation
// unsupported on every other product.
func giteaFamily(pkg, method string, gitea, forgejo *Entry) []Entry {
	out := make([]Entry, 0, len(Products))
	for _, p := range Products {
		e := Entry{Method: method, Package: pkg, Product: p, Support: Unsupported}
		switch {
		case p == Gitea:
			e = *gitea
		case p == Forgejo && forgejo != nil:
			e = *forgejo
		}
		e.Method, e.Package, e.Product = method, pkg, p
		if e.Support == "" {
			e.Support = Supported
		}
		out = append(out, e)
	}
	return out
}

// giteaActionsEntries is gitea/actions's rows.
func giteaActionsEntries() []Entry {
	const (
		rerun   = "POST /repos/{owner}/{repo}/actions/runs/{run}/rerun"
		approve = "POST /repos/{owner}/{repo}/actions/runs/{run}/approve"
	)
	floored := func(p Product, name, floor string) Row {
		row := baseWrite(p, name)
		row.Floor = floor
		return row
	}
	one := func(method string, row *Row, exercises string) *Entry {
		return &Entry{
			Variants: []Variant{{Name: method, Row: row.Name}}, Rows: []Row{*row},
			Exercises: exercises + giteaWriteMoved, Requests: Requests{Min: 1, Max: 1},
		}
	}
	giteaRerun, forgejoRerun := floored(Gitea, rerun, floorGiteaRerun), floored(Forgejo, rerun, floorForgejoRerun)
	giteaApprove := floored(Gitea, approve, floorGiteaApprove)
	return append(
		giteaFamily(pkgGiteaActions, "actions.RerunRun",
			one("actions.RerunRun", &giteaRerun, "POST /api/v1/repos/{owner}/{repo}/actions/runs/{run}/rerun, served from 1.26; a run still going answers 400 (services/actions/rerun.go:71-74 at v1.27.3)"),
			one("actions.RerunRun", &forgejoRerun, "POST /api/v1/repos/{owner}/{repo}/actions/runs/{run}/rerun, served from 17, which starts any finished run again (routers/api/v1/repo/action.go:1167-1237 at v17.0.3)")),
		giteaFamily(pkgGiteaActions, "actions.ApproveRun",
			one("actions.ApproveRun", &giteaApprove, "POST /api/v1/repos/{owner}/{repo}/actions/runs/{run}/approve, served from 28; a run that never awaited approval answers 409, read as KindConflict (routers/api/v1/repo/actions_run.go:160-205 at v28.4.0)"),
			&Entry{Support: Unsupported})...,
	)
}

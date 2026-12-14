package spec

const pkgGiteaActions = "gitea/actions"

// The first releases serving a Gitea-family route, which the driver also
// answers from where an instance serves no API document. Read 14 Dec 2026 in
// the document each Gitea tag ships: the lock absent at v1.23.8 and present at
// v1.24.0, both run re-runs absent at v1.25.0 and present at v1.26.0; the
// approval from 28 (routers/api/v1/api.go at v28.0.0, absent at v1.27.3).
// Forgejo's lock and re-run are absent from its v16.0 branch's document and
// present in v17.0's, read 13 Dec 2026.
const (
	FloorGiteaLock    = "1.24"
	FloorGiteaRerun   = "1.26"
	floorGiteaApprove = "28"
	FloorForgejoLock  = "17"
	FloorForgejoRerun = "17"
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
	giteaRerun, forgejoRerun := floored(Gitea, rerun, FloorGiteaRerun), floored(Forgejo, rerun, FloorForgejoRerun)
	giteaApprove := floored(Gitea, approve, floorGiteaApprove)
	return append(
		giteaFamily(pkgGiteaActions, "actions.RerunRun",
			one("actions.RerunRun", &giteaRerun, "POST /api/v1/repos/{owner}/{repo}/actions/runs/{run}/rerun, served from "+FloorGiteaRerun+"; a run still going answers 400 (services/actions/rerun.go:71-74 at v1.27.3)"),
			one("actions.RerunRun", &forgejoRerun, "POST /api/v1/repos/{owner}/{repo}/actions/runs/{run}/rerun, served from "+FloorForgejoRerun+", which starts any finished run again (routers/api/v1/repo/action.go:1167-1237 at v17.0.3)")),
		giteaFamily(pkgGiteaActions, "actions.ApproveRun",
			one("actions.ApproveRun", &giteaApprove, "POST /api/v1/repos/{owner}/{repo}/actions/runs/{run}/approve, served from 28; a run that never awaited approval answers 409, read as KindConflict (routers/api/v1/repo/actions_run.go:160-205 at v28.4.0)"),
			&Entry{Support: Unsupported})...,
	)
}

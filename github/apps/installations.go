package apps

import (
	"context"
	"net/http"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// ReadApp is the App c's credential is the JWT of.
//
// Per forge:
//
//	GitHub   GET /app, under the App's JWT; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	apps.ReadApp  GitHub core, estimate 1, 1 point
func ReadApp(ctx context.Context, c *forgeapi.Client) (_ App, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	var w wireApp
	if _, err := x.Read(ctx, opReadApp, &seam.Call{}, &w); err != nil {
		return App{}, err
	}
	return app(x, &w), nil
}

// ListInstallations is one page of the installations of the App c's
// credential is the JWT of. [forgeapi.WithPageBound] and
// [forgeapi.WithAfter] page it, and [forgeapi.ListAll] walks it.
//
// Per forge:
//
//	GitHub   GET /app/installations, under the App's JWT; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests per page
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	apps.ListInstallations  GitHub core, estimate 1, 1 point
func ListInstallations(ctx context.Context, c *forgeapi.Client, opts ...forgeapi.ListOption) (_ forgeapi.Page[Installation], err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	return seam.List(ctx, x, opListInstallations, &seam.Call{}, opts,
		func(_ seam.Answer, w *[]wireInstallation) (seam.Rows[Installation], error) {
			return seam.Rows[Installation]{Items: installations(x, *w), Answered: len(*w)}, nil
		})
}

func installations(x *seam.Conn, w []wireInstallation) []Installation {
	rows := make([]Installation, 0, len(w))
	for i := range w {
		rows = append(rows, installation(x, &w[i]))
	}
	return rows
}

// ReadInstallation is installation id of the App c's credential is the JWT
// of. The App's JWT sees every installation the App has, so one GitHub
// answers 404 for is gone, [forgeapi.KindNotFound] with [forgeapi.CodeGone]:
// uninstalled, or installed again under a new id [ListInstallations] finds
// by its account.
//
// Per forge:
//
//	GitHub   GET /app/installations/{installation_id}, under the App's JWT, a 404 read as an installation gone; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	apps.ReadInstallation  GitHub core, estimate 1, 1 point
func ReadInstallation(ctx context.Context, c *forgeapi.Client, id int64) (_ Installation, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := installationCall(id)
	if err != nil {
		return Installation{}, err
	}
	call.Answers = []int{http.StatusNotFound}
	var w wireInstallation
	a, err := x.Read(ctx, opReadInstallation, call, &w)
	switch {
	case err != nil:
		return Installation{}, err
	case a.Status == http.StatusNotFound:
		return Installation{}, a.Refuse(forgeapi.CodeGone, seam.Say("the App holds no installation by this id"))
	}
	return installation(x, &w), nil
}

// installationCall is the call naming installation n.
func installationCall(n int64) (*seam.Call, error) {
	segment, err := seam.ID(n)
	if err != nil {
		return nil, err
	}
	return &seam.Call{Segments: []string{segment}}, nil
}

// DeleteInstallation uninstalls installation id of the App c's credential
// is the JWT of. An installation GitHub answers 404 for is already deleted,
// which answers nil.
//
// Per forge:
//
//	GitHub   DELETE /app/installations/{installation_id}, under the App's JWT, a 404 read as already deleted; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	apps.DeleteInstallation  GitHub core, estimate 1, 5 points
func DeleteInstallation(ctx context.Context, c *forgeapi.Client, id int64) (err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := installationCall(id)
	if err != nil {
		return err
	}
	call.Answers = []int{http.StatusNotFound}
	_, err = x.Write(ctx, opDeleteInstallation, call, nil)
	return err
}

// SuspendInstallation suspends installation id of the App c's credential is
// the JWT of: its tokens are refused until [UnsuspendInstallation].
//
// Per forge:
//
//	GitHub   PUT /app/installations/{installation_id}/suspended, under the App's JWT; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	apps.SuspendInstallation  GitHub core, estimate 1, 5 points
func SuspendInstallation(ctx context.Context, c *forgeapi.Client, id int64) (err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := installationCall(id)
	if err != nil {
		return err
	}
	_, err = x.Write(ctx, opSuspendInstallation, call, nil)
	return err
}

// UnsuspendInstallation lifts installation id's suspension.
//
// Per forge:
//
//	GitHub   DELETE /app/installations/{installation_id}/suspended, under the App's JWT; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	apps.UnsuspendInstallation  GitHub core, estimate 1, 5 points
func UnsuspendInstallation(ctx context.Context, c *forgeapi.Client, id int64) (err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := installationCall(id)
	if err != nil {
		return err
	}
	_, err = x.Write(ctx, opUnsuspendInstallation, call, nil)
	return err
}

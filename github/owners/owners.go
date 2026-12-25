// Package owners reads GitHub owner facts the base does not carry, because
// Gitea and Forgejo serve no such route: an owner by its account id, and an
// organization's plan. It answers github.com and GHES; on any other product
// every function answers [forgeapi.KindUnsupported] with
// [forgeapi.CodeCapabilityUnsupported] before any request.
package owners

import (
	"context"
	"net/http"
	"strconv"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Feature names one of this package's reads for [Offered].
type Feature int

// The features. FeatureUnknown, the zero value, names none.
const (
	FeatureUnknown Feature = iota
	// FeatureByID is [ReadByID].
	FeatureByID
	// FeaturePlan is [ReadPlan].
	FeaturePlan
)

// Offered is whether c serves f, and why, from what c holds; it sends
// nothing. A GHES client answers [forgeapi.SupportUnknown] until a read of
// the instance's version answered.
func Offered(c *forgeapi.Client, f Feature) (forgeapi.Support, forgeapi.Evidence) {
	switch f {
	case FeatureByID:
		return seam.Of(c).Support(opReadByID)
	case FeaturePlan:
		return seam.Of(c).Support(opReadPlan)
	case FeatureUnknown:
	}
	return forgeapi.SupportUnknown, forgeapi.Evidence{Source: forgeapi.EvidenceDefault, Detail: "no feature named"}
}

// account is the part of GitHub's account record ReadByID reads.
type account struct {
	Login  string `json:"login"`
	Type   string `json:"type"`
	WebURL string `json:"html_url"`
	ID     int64  `json:"id"`
}

// ReadByID is the user or organization whose account id is forgeID, under its
// current login, so a renamed owner or a user converted to an organization is
// followed. No account by that id answers [forgeapi.KindNotFound] with
// [forgeapi.CodeOwnerUnresolved]; a record naming another id or no login
// answers [forgeapi.CodeAnswerMismatch]. It is served anonymously.
//
// Per forge:
//
//	GitHub   GET /user/{account_id}, which answers a user or an organization by its account id, on GHES from 3.9; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	owners.ReadByID  GitHub core, estimate 1, 1 point, served anonymously
func ReadByID(ctx context.Context, c *forgeapi.Client, forgeID int64) (_ forgeapi.Owner, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	var rec account
	a, err := x.Read(ctx, opReadByID, &seam.Call{
		Segments: []string{strconv.FormatInt(forgeID, 10)},
		Answers:  []int{http.StatusNotFound},
	}, &rec)
	if err != nil {
		return forgeapi.Owner{}, err
	}
	if a.Status == http.StatusNotFound {
		return forgeapi.Owner{}, a.Refuse(forgeapi.CodeOwnerUnresolved, seam.Say("no account has this id"))
	}
	if rec.ID != forgeID || rec.Login == "" {
		return forgeapi.Owner{}, a.Refuse(forgeapi.CodeAnswerMismatch, seam.Say("the account record names another account than the id asked for"))
	}
	return forgeapi.Owner{ForgeID: rec.ID, Login: rec.Login, Kind: kindOf(rec.Type), WebURL: rec.WebURL}, nil
}

// kindOf is the owner kind GitHub's account type names.
func kindOf(recordType string) forgeapi.OwnerKind {
	switch recordType {
	case "User", "Bot":
		return forgeapi.OwnerUser
	case "Organization":
		return forgeapi.OwnerOrg
	}
	return forgeapi.OwnerUnknown
}

// Plan is an organization's GitHub plan.
type Plan struct {
	// Name is GitHub's plan name, such as "free" or "team", an open string
	// GitHub enumerates no members of; compare it yourself.
	Name string
}

// organization is the part of GitHub's organization record ReadPlan reads.
type organization struct {
	Plan *struct {
		Name string `json:"name"`
	} `json:"plan"`
}

// ReadPlan is organization org's plan. GitHub answers the plan only to the
// organization's owner or an App holding the organization plan permission,
// so an answer with no plan is [forgeapi.KindForbidden] with
// [forgeapi.CodeScopeInsufficient] and [forgeapi.Error.Needs]
// ["organization_plan"], never an empty plan that reads as free.
//
// Per forge:
//
//	GitHub   GET /orgs/{org}, whose plan object GitHub answers only to the organization's owner or an App holding the organization plan permission; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	owners.ReadPlan  GitHub core, estimate 1, 1 point
func ReadPlan(ctx context.Context, c *forgeapi.Client, org string) (_ Plan, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	var rec organization
	a, err := x.Read(ctx, opReadPlan, &seam.Call{Segments: []string{org}}, &rec)
	if err != nil {
		return Plan{}, err
	}
	if rec.Plan == nil || rec.Plan.Name == "" {
		return Plan{}, a.Refuse(forgeapi.CodeScopeInsufficient, seam.Say("the organization record carries no plan; only its owner or an App with the organization plan permission reads it"))
	}
	return Plan{Name: rec.Plan.Name}, nil
}

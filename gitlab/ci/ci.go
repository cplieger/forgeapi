// Package ci starts GitLab CI/CD work the base does not: the manual jobs a
// pipeline waits on. It answers gitlab.com and self-managed GitLab; on any
// other product every function answers [forgeapi.KindUnsupported] with
// [forgeapi.CodeCapabilityUnsupported] before any request.
//
// Every write is sent once and never retried: a write whose answer was lost
// answers [forgeapi.CodeOutcomeUnknown], and the caller reads back to learn
// whether GitLab acted.
package ci

import (
	"context"
	"net/url"
	"strconv"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Feature names a group of this package's functions for [Offered].
type Feature int

// The features. FeatureUnknown, the zero value, names none.
const (
	FeatureUnknown Feature = iota
	// FeatureManualJobs is [PlayManualJobs].
	FeatureManualJobs
)

// Offered is whether c serves every function of f, and why, from what c
// holds; it sends nothing.
func Offered(c *forgeapi.Client, f Feature) (forgeapi.Support, forgeapi.Evidence) {
	if f == FeatureManualJobs {
		return seam.Of(c).Support(opPlayManualJobs)
	}
	return forgeapi.SupportUnknown, forgeapi.Evidence{Source: forgeapi.EvidenceDefault, Detail: "no feature named"}
}

// Job is one job [PlayManualJobs] started.
type Job struct {
	// Name is the job's name.
	Name string
	// Stage is the stage the job belongs to.
	Stage string
	// WebURL is the job's page.
	WebURL string
	// ID is the job's id.
	ID int64
	// Trigger reports a trigger job, which starts a downstream pipeline.
	Trigger bool
}

type wireJob struct {
	Name         string `json:"name"`
	Stage        string `json:"stage"`
	Status       string `json:"status"`
	WebURL       string `json:"web_url"`
	ID           int64  `json:"id"`
	AllowFailure bool   `json:"allow_failure"`
}

// The pages a list of a pipeline's manual jobs is read in: 100 rows, GitLab's
// most (config/initializers/kaminari_config.rb at v19.6.3-ee), and at most
// pageCeiling of them.
const (
	pageSize    = 100
	pageCeiling = 20
)

// PlayManualJobs starts the manual jobs pipeline pipelineID of repo waits
// on and answers them: the latest manual job and trigger job whose
// allow_failure is false, the ones GitLab holds the pipeline's status on
// (lib/gitlab/ci/status/composite.rb at v19.6.3-ee). A job allowed to fail
// is left for a person; none held sends no write. A refused start answers
// the jobs started before it beside the error. Over 2,000 of either kind is
// refused [forgeapi.CodeRequestInvalid] before any write.
//
// Per forge:
//
//	GitHub   no route: this product carries no such verb, so the call is refused
//	GitLab   GET /projects/{id}/pipelines/{pipeline_id}/jobs and GET /projects/{id}/pipelines/{pipeline_id}/bridges, each scope=manual in 100-row pages to its end, at most 20 pages, the next page while the answer names the page after it, in x-next-page or the link field's next relation, an answer naming another page, naming one twice, naming two pages in its two fields or stating neither a next page nor the end refused answer_mismatch, then POST /projects/{id}/jobs/{job_id}/play for each job whose allow_failure is false, a page per 100 manual jobs of each list, 2 to 40 requests plus one per row
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	ci.PlayManualJobs  GitLab throttle_authenticated_api, estimate 1
func PlayManualJobs(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, pipelineID int64) (_ []Job, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	pipeline, err := seam.ID(pipelineID)
	if err != nil {
		return nil, err
	}
	held, err := blocking(ctx, x, repo, pipeline)
	if err != nil {
		return nil, err
	}
	started := make([]Job, 0, len(held))
	for _, j := range held {
		call, err := seam.GitLabProject(repo, strconv.FormatInt(j.ID, 10))
		if err != nil {
			return started, err
		}
		call.Row = rowPlay
		if _, err := x.Write(ctx, opPlayManualJobs, call, nil); err != nil {
			return started, err
		}
		started = append(started, j)
	}
	return started, nil
}

// The rows PlayManualJobs sends.
const (
	rowJobs    = "GET /projects/{id}/pipelines/{pipeline_id}/jobs"
	rowBridges = "GET /projects/{id}/pipelines/{pipeline_id}/bridges"
	rowPlay    = "POST /projects/{id}/jobs/{job_id}/play"
)

// blocking is every manual job and trigger job of the pipeline whose
// allow_failure is false.
func blocking(ctx context.Context, x *seam.Conn, repo forgeapi.RepoRef, pipeline string) ([]Job, error) {
	var held []Job
	for _, list := range []struct {
		row     string
		trigger bool
	}{{rowJobs, false}, {rowBridges, true}} {
		rows, err := manual(ctx, x, repo, pipeline, list.row)
		if err != nil {
			return nil, err
		}
		for i := range rows {
			if w := &rows[i]; w.Status == "manual" && !w.AllowFailure {
				held = append(held, Job{Name: w.Name, Stage: w.Stage, WebURL: w.WebURL, ID: w.ID, Trigger: list.trigger})
			}
		}
	}
	return held, nil
}

// manual is every row of the pipeline's list row in status manual, read
// page by page to its end ([seam.Answer.StatesNext]).
func manual(ctx context.Context, x *seam.Conn, repo forgeapi.RepoRef, pipeline, row string) ([]wireJob, error) {
	var out []wireJob
	for page := 1; page <= pageCeiling; page++ {
		call, err := seam.GitLabProject(repo, pipeline)
		if err != nil {
			return nil, err
		}
		call.Row = row
		call.Query = url.Values{"scope": {"manual"}, "page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(pageSize)}}
		var rows []wireJob
		a, err := x.Read(ctx, opPlayManualJobs, call, &rows)
		if err != nil {
			return nil, err
		}
		more, err := a.StatesNext(page)
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
		if !more {
			return out, nil
		}
	}
	return nil, seam.Invalid(seam.Say("the pipeline holds more manual jobs than one call reads"))
}

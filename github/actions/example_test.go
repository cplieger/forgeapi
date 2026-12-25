package actions_test

import (
	"context"
	"errors"
	"fmt"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/actions"
	"github.com/cplieger/go/core/masked"
)

// ExampleListWorkflowRuns lists one workflow's finished runs and reads how
// each ended.
//
// The example carries no Output comment, so the toolchain compiles it and
// does not run it: it names github.com, which a test does not reach.
func ExampleListWorkflowRuns() {
	ctx := context.Background()

	conn := forgeapi.Connection{WebBaseURL: "https://github.com", Family: forgeapi.FamilyGitHub}
	src, err := forgeapi.NewStaticSource(conn, masked.NewSecret("a-personal-access-token"))
	if err != nil {
		fmt.Println(err)
		return
	}
	conn.Credential = src
	client, err := forgeapi.Open(ctx, conn)
	if err != nil {
		fmt.Println(err)
		return
	}
	defer client.Close()

	repo := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "octo-org/octo-repo"}
	runs, err := actions.ListWorkflowRuns(ctx, client, repo, "ci.yaml", forgeapi.WithRunState(forgeapi.RunCompleted))
	var ferr *forgeapi.Error
	switch {
	case errors.As(err, &ferr) && ferr.Kind == forgeapi.KindUnsupported:
		fmt.Println("this forge serves no workflow runs")
		return
	case err != nil:
		fmt.Println(err)
		return
	}
	for _, run := range runs.Items {
		fmt.Println(run.Ref.Number, run.HeadSHA, run.Conclusion)
	}
}

package forgeapi

import (
	"context"
	"net/http"

	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// githubSHAMedia asks the commit route for the commit's id alone, as text
// (https://docs.github.com/en/rest/commits/commits#get-a-commit, custom media
// types), rather than the commit with up to 300 changed files.
const githubSHAMedia = "application/vnd.github.sha"

// githubSHABytes bounds the id answer: a SHA-256 id is 64 bytes.
const githubSHABytes = 128

func (c *githubClient) resolveRef(ctx context.Context, repo RepoRef, ref string) (Commit, error) {
	const op = "ResolveRef"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return Commit{}, err
	}
	var moved githubRename
	sha, err := c.commitSHA(ctx, op, repo, ref, &moved)
	if err != nil {
		return Commit{}, err
	}
	return c.gitCommit(ctx, op, repo, sha, &moved)
}

// commitSHA is the full id of the commit ref names, read as text.
func (c *githubClient) commitSHA(ctx context.Context, op string, repo RepoRef, ref string, moved *githubRename) (string, error) {
	path, err := transport.BuildPath(transport.Literal(githubRepoRoute(repo, "/commits/")), transport.Ref(ref))
	if err != nil {
		return "", err
	}
	resp, err := c.send(ctx, "GET /repos/{owner}/{repo}/commits/{ref}", &transport.Request{
		Op: op, Method: http.MethodGet, Built: path, Accept: githubSHAMedia, RawAnswer: true, MaxBytes: githubSHABytes,
	})
	if refused := c.repoAnswer(ctx, op, resp, err, moved); refused != nil {
		return "", refused
	}
	if sha := string(resp.Body); answersRef(sha, ref) {
		return sha, nil
	}
	return "", commitMismatch(ctx, c.core, op, transport.REST(http.MethodGet), resp)
}

// gitCommit is the git commit object of sha, which must answer that id.
func (c *githubClient) gitCommit(ctx context.Context, op string, repo RepoRef, sha string, moved *githubRename) (Commit, error) {
	var record githubwire.GitCommit
	path, err := transport.BuildPath(transport.Literal(githubRepoRoute(repo, "/git/commits/")), transport.Segment(sha))
	if err != nil {
		return Commit{}, err
	}
	resp, err := c.send(ctx, "GET /repos/{owner}/{repo}/git/commits/{sha}", &transport.Request{
		Op: op, Method: http.MethodGet, Built: path, Into: &record,
	})
	if refused := c.repoAnswer(ctx, op, resp, err, moved); refused != nil {
		return Commit{}, refused
	}
	parents := make([]string, 0, len(record.Parents))
	for _, p := range record.Parents {
		parents = append(parents, p.SHA)
	}
	commit := Commit{
		SHA: record.SHA, Message: record.Message, Author: record.Author.Name,
		AuthoredAt: record.Author.Date, CommittedAt: record.Committer.Date, WebURL: record.WebURL, Parents: parents,
	}
	if commit.SHA != sha || !fullCommit(&commit, sha) {
		return Commit{}, commitMismatch(ctx, c.core, op, transport.REST(http.MethodGet), resp)
	}
	return commit, nil
}

package forgeapi

import (
	"context"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// giteaMergeUnserved is the refusal of a merge operation op on a family
// this library does not merge on yet.
func giteaMergeUnserved(ctx context.Context, conn *transport.Conn, op string) *transport.Failure {
	return conn.Refuse(ctx, op, "merge", transport.SupportUnknown, transport.Evidence{
		Source: string(EvidenceDefault), Detail: transport.Own("this product's merge is not served by this library yet"),
	})
}

func (c *giteaClient) mergePR(ctx context.Context, _ RepoRef, _ PRRef, _ *MergeRequest) (MergeOutcome, error) {
	return MergeOutcome{}, giteaMergeUnserved(ctx, c.core, "MergePR")
}

func (c *giteaClient) mergeResult(ctx context.Context, _ RepoRef, _ PRRef, _ MergeTicket) (MergeOutcome, error) {
	return MergeOutcome{}, mergeNotServed(ctx, c.core, "MergeResult")
}

func (c *giteaClient) mergeStatus(ctx context.Context, _ RepoRef, _ PRRef, _ int64) (MergeStatus, error) {
	return MergeStatus{}, giteaMergeUnserved(ctx, c.core, "MergeStatus")
}

func (c *giteaClient) cancelAutoMerge(ctx context.Context, _ RepoRef, _ PRRef, _ *CancelRequest) error {
	return giteaMergeUnserved(ctx, c.core, "CancelAutoMerge")
}

package forgeapi

import (
	"context"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

func (c *giteaClient) mergePR(ctx context.Context, _ RepoRef, _ PRRef, _ *MergeRequest) (MergeOutcome, error) {
	return MergeOutcome{}, mergeNotServed(ctx, c.core, "MergePR", "merge", transport.SupportUnknown)
}

func (c *giteaClient) mergeResult(ctx context.Context, _ RepoRef, _ PRRef, _ MergeTicket) (MergeOutcome, error) {
	return MergeOutcome{}, mergeNotServed(ctx, c.core, "MergeResult", "background_merge", transport.SupportNo)
}

func (c *giteaClient) mergeStatus(ctx context.Context, _ RepoRef, _ PRRef, _ int64) (MergeStatus, error) {
	return MergeStatus{}, mergeNotServed(ctx, c.core, "MergeStatus", "merge", transport.SupportUnknown)
}

func (c *giteaClient) cancelAutoMerge(ctx context.Context, _ RepoRef, _ PRRef, _ *CancelRequest) error {
	return mergeNotServed(ctx, c.core, "CancelAutoMerge", "merge", transport.SupportUnknown)
}

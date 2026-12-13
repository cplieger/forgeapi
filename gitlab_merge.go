package forgeapi

import (
	"context"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// mergeNotServed is the refusal of a merge operation op on a product this
// library does not merge on yet, named capability.
func mergeNotServed(ctx context.Context, conn *transport.Conn, op, capability string, support transport.Support) *transport.Failure {
	detail := "this product's merge is not served by this library yet"
	if capability == "background_merge" {
		detail = "only github.com runs a merge in the background and mints a ticket for it"
	}
	return conn.Refuse(ctx, op, capability, support, transport.Evidence{Source: string(EvidenceDefault), Detail: transport.Own(detail)})
}

func (c *gitlabClient) mergePR(ctx context.Context, _ RepoRef, _ PRRef, _ *MergeRequest) (MergeOutcome, error) {
	return MergeOutcome{}, mergeNotServed(ctx, c.core, "MergePR", "merge", transport.SupportUnknown)
}

func (c *gitlabClient) mergeResult(ctx context.Context, _ RepoRef, _ PRRef, _ MergeTicket) (MergeOutcome, error) {
	return MergeOutcome{}, mergeNotServed(ctx, c.core, "MergeResult", "background_merge", transport.SupportNo)
}

func (c *gitlabClient) mergeStatus(ctx context.Context, _ RepoRef, _ PRRef, _ int64) (MergeStatus, error) {
	return MergeStatus{}, mergeNotServed(ctx, c.core, "MergeStatus", "merge", transport.SupportUnknown)
}

func (c *gitlabClient) cancelAutoMerge(ctx context.Context, _ RepoRef, _ PRRef, _ *CancelRequest) error {
	return mergeNotServed(ctx, c.core, "CancelAutoMerge", "merge", transport.SupportUnknown)
}

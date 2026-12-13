package forgeapi

import (
	"context"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

func (c *gitlabClient) mergePR(ctx context.Context, _ RepoRef, _ PRRef, _ *MergeRequest) (MergeOutcome, error) {
	return MergeOutcome{}, c.core.Refuse(ctx, "MergePR", "", transport.SupportUnknown, transport.Evidence{Source: string(EvidenceDefault), Detail: transport.Own("this product's merge is not served by this library yet")})
}

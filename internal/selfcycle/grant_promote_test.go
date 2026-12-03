package selfcycle

import (
	"context"
	"errors"
	"testing"
)

func TestPromoteApprovedCandidate_GrantAutoIntegrationGuards(t *testing.T) {
	ctx := context.Background()

	// 1. Concessão sem N4 é rejeitada fail-closed
	_, err := PromoteApprovedCandidate(ctx, PromotionRequest{
		AuthorizePromotion:   true,
		ExpectedManifestHash: "abc",
		ExpectedDiffSHA256:   "def",
		GrantAuth: &GrantPromotionAuth{
			GrantID:           "g-low",
			GrantHash:         "hash1",
			AuthorizedBy:      "vini",
			Policy:            "explicitly_authorized_auto_integration",
			GrantMaxAuthLevel: 2, // N2 < N4
		},
	})
	if !errors.Is(err, ErrPromotionBlocked) {
		t.Fatalf("expected ErrPromotionBlocked for grant < N4, got: %v", err)
	}

	// 2. Política human_approval_required é rejeitada para promoção automática por grant
	_, err = PromoteApprovedCandidate(ctx, PromotionRequest{
		AuthorizePromotion:   true,
		ExpectedManifestHash: "abc",
		ExpectedDiffSHA256:   "def",
		GrantAuth: &GrantPromotionAuth{
			GrantID:           "g-human",
			GrantHash:         "hash2",
			AuthorizedBy:      "vini",
			Policy:            "human_approval_required",
			GrantMaxAuthLevel: 4,
		},
	})
	if !errors.Is(err, ErrPromotionBlocked) {
		t.Fatalf("expected ErrPromotionBlocked for human_approval_required policy, got: %v", err)
	}
}

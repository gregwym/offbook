package service

import (
	"context"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// DismissAllForTest stores the Skip the organizer offered before #939, so
// tests can check how existing dismissals behave now that Skip is gone.
func (s *CategorizationRuleService) DismissAllForTest(ctx context.Context, uid int64) error {
	var res ApplyResult
	b, err := s.patterns(ctx, uid, false, nil, &res)
	if err != nil {
		return err
	}
	for _, g := range b.groups {
		if err := repository.NewAICategorizationVerdictRepository(s.db).Upsert(ctx, &model.AICategorizationVerdict{UserID: uid, MerchantKey: g.skipKey, Provider: "local", Pattern: new("{}")}); err != nil {
			return err
		}
	}
	return nil
}

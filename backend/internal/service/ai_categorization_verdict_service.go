package service

import (
	"context"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// AICategorizationVerdictService is intentionally thin — it exists only so
// the handler never touches the repository directly (go-backend.md). The
// legacy merchant-only answers remain available for promotion to rules.
// Pattern answers belong to Organize (ADR 0035).
type AICategorizationVerdictService struct {
	repo repository.AICategorizationVerdictRepository
}

func NewAICategorizationVerdictService(repo repository.AICategorizationVerdictRepository) *AICategorizationVerdictService {
	return &AICategorizationVerdictService{repo: repo}
}

func (s *AICategorizationVerdictService) List(ctx context.Context, userID int64) ([]model.AICategorizationVerdict, error) {
	return s.repo.ListByUser(ctx, userID)
}

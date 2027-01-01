package service

import (
	"context"
	"errors"
	"strings"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// SavedReportService owns one person's named Reports views.
type SavedReportService struct {
	repo repository.SavedReportRepository
}

func NewSavedReportService(repo repository.SavedReportRepository) *SavedReportService {
	return &SavedReportService{repo: repo}
}

// ErrSavedReportNotFound answers a row that is absent or belongs to someone
// else, without saying which.
var ErrSavedReportNotFound = errors.New("saved report not found")

func validSavedReportScope(scope string) bool {
	return scope == model.ScopePersonal || scope == model.ScopeHousehold
}

// SavedReportInput names a new saved report.
type SavedReportInput struct {
	Scope string `json:"scope"`
	Name  string `json:"name"`
	Query string `json:"query"`
}

// SavedReportChange names the fields of a saved report to change.
type SavedReportChange struct {
	Name  *string `json:"name"`
	Query *string `json:"query"`
}

func (s *SavedReportService) List(ctx context.Context, userID int64) ([]model.SavedReport, error) {
	return s.repo.ListByUser(ctx, userID)
}

// Create adds one row. An exact copy already saved in the same book is that
// row, so bringing a device's old list up twice never makes a second copy;
// the same name with different content stays a separate row.
func (s *SavedReportService) Create(ctx context.Context, userID int64, input SavedReportInput) (*model.SavedReport, bool, error) {
	if !validSavedReportScope(input.Scope) {
		return nil, false, inputError("scope must be personal or household")
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, false, inputError("name is required")
	}
	existing, err := s.repo.FindExact(ctx, userID, input.Scope, name, input.Query)
	if err == nil {
		return existing, false, nil
	}
	if !errors.Is(err, repository.ErrNotFound) {
		return nil, false, err
	}
	row := &model.SavedReport{UserID: userID, Scope: input.Scope, Name: name, Query: input.Query}
	if err := s.repo.Create(ctx, row); err != nil {
		return nil, false, err
	}
	return row, true, nil
}

func (s *SavedReportService) Update(ctx context.Context, userID, id int64, change SavedReportChange) (*model.SavedReport, error) {
	set := map[string]any{}
	if change.Name != nil {
		name := strings.TrimSpace(*change.Name)
		if name == "" {
			return nil, inputError("name is required")
		}
		set["name"] = name
	}
	if change.Query != nil {
		set["query"] = *change.Query
	}
	if len(set) == 0 {
		return nil, inputError("no change named")
	}
	row, err := s.repo.Update(ctx, userID, id, set)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, ErrSavedReportNotFound
	}
	return row, err
}

func (s *SavedReportService) Delete(ctx context.Context, userID, id int64) error {
	err := s.repo.Delete(ctx, userID, id)
	if errors.Is(err, repository.ErrNotFound) {
		return ErrSavedReportNotFound
	}
	return err
}

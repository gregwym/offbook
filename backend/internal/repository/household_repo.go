package repository

import (
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
)

// HouseholdRepository reads and writes one household: its name, members,
// invites, and the accounts its members share.
type HouseholdRepository struct{ db *gorm.DB }

func NewHouseholdRepository(db *gorm.DB) *HouseholdRepository {
	return &HouseholdRepository{db: db}
}

func (r *HouseholdRepository) Create(ctx context.Context, h *model.Household) error {
	return r.db.WithContext(ctx).Create(h).Error
}

func (r *HouseholdRepository) GetByID(ctx context.Context, id int64) (*model.Household, error) {
	return firstRow[model.Household](r.db.WithContext(ctx).Where("id = ?", id))
}

func (r *HouseholdRepository) Update(ctx context.Context, h *model.Household) error {
	return changedRow(r.db.WithContext(ctx).Save(h))
}

func (r *HouseholdRepository) SoftDelete(ctx context.Context, id int64) error {
	return changedRow(r.db.WithContext(ctx).Delete(&model.Household{}, id))
}

func (r *HouseholdRepository) AddMember(ctx context.Context, m *model.HouseholdMember) error {
	return r.db.WithContext(ctx).Create(m).Error
}

// MemberByUser returns the user's membership. A person has one at most.
func (r *HouseholdRepository) MemberByUser(ctx context.Context, userID int64) (*model.HouseholdMember, error) {
	return firstRow[model.HouseholdMember](r.db.WithContext(ctx).Where("user_id = ?", userID))
}

// Members lists everyone in the household, the owner first.
func (r *HouseholdRepository) Members(ctx context.Context, householdID int64) ([]model.HouseholdMember, error) {
	var out []model.HouseholdMember
	err := r.db.WithContext(ctx).
		Where("household_id = ?", householdID).
		Order("CASE role WHEN 'owner' THEN 0 WHEN 'contributor' THEN 1 ELSE 2 END, id").
		Find(&out).Error
	return out, err
}

func (r *HouseholdRepository) UpdateRole(ctx context.Context, memberID int64, role string) error {
	return changedRow(r.db.WithContext(ctx).Model(&model.HouseholdMember{}).Where("id = ?", memberID).Update("role", role))
}

// RemoveMember ends a membership together with everything the member shared.
func (r *HouseholdRepository) RemoveMember(ctx context.Context, m *model.HouseholdMember) error {
	db := r.db.WithContext(ctx)
	err := db.
		Where("household_id = ? AND account_id IN (SELECT id FROM accounts WHERE user_id = ?)", m.HouseholdID, m.UserID).
		Delete(&model.AccountShare{}).Error
	if err != nil {
		return err
	}
	return changedRow(db.Delete(&model.HouseholdMember{}, m.ID))
}

func (r *HouseholdRepository) CreateInvite(ctx context.Context, i *model.HouseholdInvite) error {
	return r.db.WithContext(ctx).Create(i).Error
}

func (r *HouseholdRepository) InviteByTokenHash(ctx context.Context, tokenHash string) (*model.HouseholdInvite, error) {
	return firstRow[model.HouseholdInvite](r.db.WithContext(ctx).Where("token_hash = ?", tokenHash))
}

// UseInvite marks the invite as used by this user, or returns ErrNotFound when
// somebody used it first.
func (r *HouseholdRepository) UseInvite(ctx context.Context, id, userID int64, at time.Time) error {
	return changedRow(r.db.WithContext(ctx).
		Model(&model.HouseholdInvite{}).
		Where("id = ? AND accepted_at IS NULL", id).
		Updates(map[string]any{"accepted_at": at, "accepted_by": userID}))
}

// SharesOfAccount lists who sees one account.
func (r *HouseholdRepository) SharesOfAccount(ctx context.Context, accountID int64) ([]model.AccountShare, error) {
	var out []model.AccountShare
	err := r.db.WithContext(ctx).Where("account_id = ?", accountID).Order("household_id").Find(&out).Error
	return out, err
}

// Shares lists the open accounts the household's members share.
func (r *HouseholdRepository) Shares(ctx context.Context, householdID int64) ([]model.AccountShare, error) {
	var out []model.AccountShare
	err := r.db.WithContext(ctx).
		Joins("JOIN accounts a ON a.id = account_shares.account_id AND a.deleted_at IS NULL").
		Where("account_shares.household_id = ?", householdID).
		Order("account_shares.account_id").
		Find(&out).Error
	return out, err
}

// Share sets what the household sees of an account.
func (r *HouseholdRepository) Share(ctx context.Context, accountID, householdID int64, visibility string) (*model.AccountShare, error) {
	s := model.AccountShare{AccountID: accountID, HouseholdID: householdID, Visibility: visibility}
	err := r.db.WithContext(ctx).Clauses(
		clause.OnConflict{
			Columns:   []clause.Column{{Name: "account_id"}, {Name: "household_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"visibility", "updated_at"}),
		},
		clause.Returning{},
	).Create(&s).Error
	return &s, err
}

// Unshare makes the account private to its owner.
func (r *HouseholdRepository) Unshare(ctx context.Context, accountID, householdID int64) error {
	return r.db.WithContext(ctx).
		Where("account_id = ? AND household_id = ?", accountID, householdID).
		Delete(&model.AccountShare{}).Error
}

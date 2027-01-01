package repository

import (
	"context"
	"time"

	"github.com/shopspring/decimal"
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

// KeepMember reads a membership and holds it until the transaction ends, so
// that the member cannot leave in between.
func (r *HouseholdRepository) KeepMember(ctx context.Context, userID int64) (*model.HouseholdMember, error) {
	return firstRow[model.HouseholdMember](r.db.WithContext(ctx).
		Clauses(clause.Locking{Strength: clause.LockingStrengthShare}).Where("user_id = ?", userID))
}

// RemoveMember ends a membership together with everything the member shared.
// The membership goes first: a share being saved at the same moment holds it,
// so it is either finished and removed here, or refused.
func (r *HouseholdRepository) RemoveMember(ctx context.Context, m *model.HouseholdMember) error {
	db := r.db.WithContext(ctx)
	if err := changedRow(db.Delete(&model.HouseholdMember{}, m.ID)); err != nil {
		return err
	}
	return db.
		Where("household_id = ? AND account_id IN (SELECT id FROM accounts WHERE user_id = ?)", m.HouseholdID, m.UserID).
		Delete(&model.AccountShare{}).Error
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

// SharedAccount is one account a household member shares, with its owner.
type SharedAccount struct {
	AccountID, UserID int64
	Visibility        string
}

// Shares lists the open accounts the household's current members share and do
// not hide.
func (r *HouseholdRepository) Shares(ctx context.Context, householdID int64) ([]SharedAccount, error) {
	var out []SharedAccount
	err := r.shares(ctx).Where("account_shares.household_id = ?", householdID).
		Select("account_shares.account_id, a.user_id, account_shares.visibility").
		Order("account_shares.account_id").
		Scan(&out).Error
	return out, err
}

// SharedWith lists the accounts that Shares gives for the households of these
// users, each once.
func (r *HouseholdRepository) SharedWith(ctx context.Context, userIDs []int64) ([]int64, error) {
	var out []int64
	err := r.shares(ctx).
		Where("account_shares.household_id IN (SELECT household_id FROM household_members WHERE user_id IN ?)", userIDs).
		Distinct().Order("account_shares.account_id").
		Pluck("account_shares.account_id", &out).Error
	return out, err
}

func (r *HouseholdRepository) shares(ctx context.Context) *gorm.DB {
	return r.db.WithContext(ctx).Model(&model.AccountShare{}).
		Joins("JOIN accounts a ON a.id = account_shares.account_id AND a.deleted_at IS NULL AND a.is_active").
		Joins("JOIN household_members m ON m.user_id = a.user_id AND m.household_id = account_shares.household_id")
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

// AccountVisibility is one of the user's own accounts and what their
// household sees of it: private, reports_only or full_read.
type AccountVisibility struct {
	AccountID   int64  `json:"account_id"`
	Name        string `json:"name"`
	AccountType string `json:"account_type"`
	Currency    string `json:"currency"`
	Visibility  string `json:"visibility"`
}

// MyAccountVisibilities lists the user's visible accounts with what their
// household sees of each. An account without a share is private.
func (r *HouseholdRepository) MyAccountVisibilities(ctx context.Context, userID, householdID int64) ([]AccountVisibility, error) {
	out := []AccountVisibility{}
	err := r.db.WithContext(ctx).Raw(`
		SELECT a.id AS account_id, a.name, a.account_type, COALESCE(cur.symbol, 'USD') AS currency,
			COALESCE(s.visibility, 'private') AS visibility
		FROM accounts a
		LEFT JOIN assets cur ON cur.id = a.primary_quote_asset_id
		LEFT JOIN account_shares s ON s.account_id = a.id AND s.household_id = ?
		WHERE a.user_id = ? AND a.deleted_at IS NULL AND a.is_active
		ORDER BY a.name, a.id`, householdID, userID).Scan(&out).Error
	return out, err
}

// AccountLedger returns one page of an account's ledger rows, newest first,
// plus how many rows it has in all. It reads every kind of entry (flows,
// transfers, loan payments, trades, openings and adjustments) and hidden
// rows too, because balances include them. The caller has already checked
// that the book may name this account.
func (r *HouseholdRepository) AccountLedger(ctx context.Context, accountID int64, limit, offset int) ([]model.Transaction, int64, error) {
	db := r.db.WithContext(ctx)
	q := db.Model(&model.Transaction{}).
		Where("user_id = (SELECT user_id FROM accounts WHERE id = ?)", accountID).
		Where("account_id = ?", accountID)
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if total == 0 || int64(offset) >= total {
		return []model.Transaction{}, total, nil
	}
	rows := []model.Transaction{}
	err := q.Select(`id, user_id, account_id, asset_id, category_id, kind, amount, description,
			description_clean, merchant_name, transaction_date, posted_date, source, transfer_pair_id,
			notes, hidden_at, pending, tags, total_cost, created_at, updated_at`).
		Order("transaction_date DESC, id DESC").Limit(limit).Offset(offset).Find(&rows).Error
	if err != nil {
		return nil, 0, err
	}
	ids := make([]int64, len(rows))
	at := make(map[int64]int, len(rows))
	for i := range rows {
		ids[i] = rows[i].ID
		at[rows[i].ID] = i
	}
	var splits []model.TransactionSplit
	if err := db.Where("transaction_id IN ?", ids).Order("id ASC").Find(&splits).Error; err != nil {
		return nil, 0, err
	}
	for _, sp := range splits {
		i := at[sp.TransactionID]
		rows[i].Splits = append(rows[i].Splits, sp)
	}
	for i := range rows {
		if len(rows[i].Splits) == 0 {
			continue
		}
		sum := decimal.Zero
		for _, sp := range rows[i].Splits {
			sum = sum.Add(sp.Amount)
		}
		rows[i].SplitsNeedAttention = !sum.Equal(rows[i].Amount)
	}
	ownerID := rows[0].UserID
	if err := AttachCSVDisplayNames(ctx, db, ownerID, rows); err != nil {
		return nil, 0, err
	}
	if err := AttachPaymentPlatforms(ctx, db, ownerID, rows); err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

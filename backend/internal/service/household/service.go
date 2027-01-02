// Package household owns a household: who is in it, what each may do, and
// which accounts its members share. What a household shares is read through
// Book, so every report and plan works the same for a person and a household.
package household

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

// InviteTTL is how long a freshly minted invite token remains acceptable.
const InviteTTL = 7 * 24 * time.Hour

// Detail is a household with its members, owner first, and the reader's role.
type Detail struct {
	Household *model.Household        `json:"household"`
	Members   []model.HouseholdMember `json:"members"`
	Role      string                  `json:"role"`
}

// NewInvite carries the raw token, which only its creator sees and which is
// not stored.
type NewInvite struct {
	Invite *model.HouseholdInvite `json:"invite"`
	Token  string                 `json:"token"`
}

// Joined is the household a user is in after accepting an invite.
type Joined struct {
	Household *model.Household       `json:"household"`
	Member    *model.HouseholdMember `json:"member"`
}

type Service struct {
	db     *gorm.DB
	secret string
	now    func() time.Time
}

func NewService(db *gorm.DB, secret string) *Service {
	return &Service{db: db, secret: secret, now: time.Now}
}

// SetClock lets tests freeze time for invite-expiry assertions.
func (s *Service) SetClock(fn func() time.Time) { s.now = fn }

// store reads and writes one household inside one transaction.
type store struct {
	*repository.HouseholdRepository
	users repository.UserRepository
}

func storeOf(db *gorm.DB) store {
	return store{HouseholdRepository: repository.NewHouseholdRepository(db), users: repository.NewUserRepository(db)}
}

func (s *Service) read() store { return storeOf(s.db) }

func (s *Service) write(ctx context.Context, fn func(store) error) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(storeOf(tx))
	})
}

// member returns the user's membership. A person is in one household at most,
// so it also says which household they mean.
func (st store) member(ctx context.Context, userID int64) (*model.HouseholdMember, error) {
	m, err := st.MemberByUser(ctx, userID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, service.ErrNoHousehold
	}
	return m, err
}

func (st store) owner(ctx context.Context, userID int64) (*model.HouseholdMember, error) {
	m, err := st.member(ctx, userID)
	if err == nil && m.Role != model.RoleOwner {
		return nil, ErrForbidden
	}
	return m, err
}

// other returns a member an owner acts on. Owners change their own membership
// by transferring ownership, leaving or dissolving the household.
func (st store) other(ctx context.Context, owner *model.HouseholdMember, targetID int64) (*model.HouseholdMember, error) {
	if targetID == owner.UserID {
		return nil, ErrCannotModifySelf
	}
	m, err := st.member(ctx, targetID)
	if errors.Is(err, service.ErrNoHousehold) || (err == nil && m.HouseholdID != owner.HouseholdID) {
		return nil, ErrMemberNotFound
	}
	return m, err
}

// join adds the user and opens the household for them by default.
func (st store) join(ctx context.Context, m *model.HouseholdMember) error {
	if _, err := st.MemberByUser(ctx, m.UserID); err == nil {
		return ErrAlreadyMember
	} else if !errors.Is(err, repository.ErrNotFound) {
		return err
	}
	if err := st.AddMember(ctx, m); err != nil {
		return fmt.Errorf("add member: %w", err)
	}
	if err := st.users.UpdateLastScope(ctx, m.UserID, model.ScopeHousehold); err != nil {
		return fmt.Errorf("open household by default: %w", err)
	}
	return nil
}

// Create makes a household owned by the user.
func (s *Service) Create(ctx context.Context, userID int64, name string) (*model.Household, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, ErrEmptyName
	}
	h := &model.Household{Name: name}
	err := s.write(ctx, func(st store) error {
		if err := st.Create(ctx, h); err != nil {
			return fmt.Errorf("create household: %w", err)
		}
		return st.join(ctx, &model.HouseholdMember{HouseholdID: h.ID, UserID: userID, Role: model.RoleOwner, JoinedAt: s.now()})
	})
	if err != nil {
		return nil, err
	}
	return h, nil
}

// Get returns the user's household.
func (s *Service) Get(ctx context.Context, userID int64) (*Detail, error) {
	st := s.read()
	m, err := st.member(ctx, userID)
	if err != nil {
		return nil, err
	}
	h, err := st.GetByID(ctx, m.HouseholdID)
	if err != nil {
		return nil, err
	}
	members, err := st.Members(ctx, m.HouseholdID)
	if err != nil {
		return nil, fmt.Errorf("list members: %w", err)
	}
	return &Detail{Household: h, Members: members, Role: m.Role}, nil
}

// Rename changes the household's name. Owner only.
func (s *Service) Rename(ctx context.Context, userID int64, name string) (*model.Household, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, ErrEmptyName
	}
	st := s.read()
	m, err := st.owner(ctx, userID)
	if err != nil {
		return nil, err
	}
	h, err := st.GetByID(ctx, m.HouseholdID)
	if err != nil {
		return nil, err
	}
	h.Name = name
	if err := st.Update(ctx, h); err != nil {
		return nil, fmt.Errorf("rename household: %w", err)
	}
	return h, nil
}

// Dissolve ends the household and everything shared in it. Owner only. The
// caller names the household they saw, so an old page cannot end another one.
func (s *Service) Dissolve(ctx context.Context, userID, seen int64) error {
	return s.write(ctx, func(st store) error {
		m, err := st.owner(ctx, userID)
		if err != nil {
			return err
		}
		if m.HouseholdID != seen {
			return ErrChanged
		}
		members, err := st.Members(ctx, m.HouseholdID)
		if err != nil {
			return err
		}
		for i := range members {
			if err := st.RemoveMember(ctx, &members[i]); err != nil {
				return err
			}
		}
		return st.SoftDelete(ctx, m.HouseholdID)
	})
}

// Leave takes the user and their accounts out of the household. An owner
// first transfers ownership, or dissolves the household. Like Dissolve, it
// takes the household they saw.
func (s *Service) Leave(ctx context.Context, userID, seen int64) error {
	return s.write(ctx, func(st store) error {
		m, err := st.member(ctx, userID)
		if err != nil {
			return err
		}
		if m.HouseholdID != seen {
			return ErrChanged
		}
		if m.Role == model.RoleOwner {
			return ErrLastOwner
		}
		return st.RemoveMember(ctx, m)
	})
}

// RemoveMember takes another member and their accounts out. Owner only.
func (s *Service) RemoveMember(ctx context.Context, userID, targetID int64) error {
	return s.write(ctx, func(st store) error {
		owner, err := st.owner(ctx, userID)
		if err != nil {
			return err
		}
		m, err := st.other(ctx, owner, targetID)
		if err != nil {
			return err
		}
		return st.RemoveMember(ctx, m)
	})
}

// UpdateMemberRole changes what another member may do. Owner only. Ownership
// itself moves through TransferOwner.
func (s *Service) UpdateMemberRole(ctx context.Context, userID, targetID int64, role string) (*model.HouseholdMember, error) {
	switch role {
	case model.RoleContributor, model.RoleViewOnly:
	case model.RoleOwner:
		return nil, ErrCannotPromoteToOwner
	default:
		return nil, ErrInvalidRole
	}
	st := s.read()
	owner, err := st.owner(ctx, userID)
	if err != nil {
		return nil, err
	}
	m, err := st.other(ctx, owner, targetID)
	if err != nil {
		return nil, err
	}
	if err := st.UpdateRole(ctx, m.ID, role); err != nil {
		return nil, fmt.Errorf("update role: %w", err)
	}
	m.Role = role
	return m, nil
}

// TransferOwner makes another member the owner and the caller a contributor.
func (s *Service) TransferOwner(ctx context.Context, userID, targetID int64) error {
	return s.write(ctx, func(st store) error {
		owner, err := st.owner(ctx, userID)
		if err != nil {
			return err
		}
		target, err := st.other(ctx, owner, targetID)
		if err != nil {
			return err
		}
		// A household has one owner at any moment, so the caller steps down first.
		if err := st.UpdateRole(ctx, owner.ID, model.RoleContributor); err != nil {
			return fmt.Errorf("demote owner: %w", err)
		}
		if err := st.UpdateRole(ctx, target.ID, model.RoleOwner); err != nil {
			return fmt.Errorf("promote member: %w", err)
		}
		return nil
	})
}

// CreateInvite mints a token that lets one person join with a role,
// contributor by default. Owner only.
func (s *Service) CreateInvite(ctx context.Context, userID int64, role string) (*NewInvite, error) {
	switch role {
	case "":
		role = model.RoleContributor
	case model.RoleContributor, model.RoleViewOnly:
	default:
		return nil, ErrInvalidRole
	}
	st := s.read()
	owner, err := st.owner(ctx, userID)
	if err != nil {
		return nil, err
	}
	token, err := auth.NewToken()
	if err != nil {
		return nil, fmt.Errorf("mint token: %w", err)
	}
	now := s.now()
	inv := &model.HouseholdInvite{
		HouseholdID: owner.HouseholdID,
		TokenHash:   auth.HashToken(token, s.secret),
		Role:        role,
		CreatedBy:   userID,
		ExpiresAt:   now.Add(InviteTTL),
		CreatedAt:   now,
	}
	if err := st.CreateInvite(ctx, inv); err != nil {
		return nil, fmt.Errorf("create invite: %w", err)
	}
	return &NewInvite{Invite: inv, Token: token}, nil
}

func (s *Service) invite(ctx context.Context, st store, token string) (*model.HouseholdInvite, error) {
	inv, err := st.InviteByTokenHash(ctx, auth.HashToken(token, s.secret))
	if errors.Is(err, repository.ErrNotFound) {
		return nil, ErrInviteNotFound
	}
	if err != nil {
		return nil, err
	}
	if !inv.ExpiresAt.After(s.now()) {
		return nil, ErrInviteExpired
	}
	return inv, nil
}

// ValidateInvite reports whether a new user can join with the token, without
// using it. Signup checks it before it creates the user.
func (s *Service) ValidateInvite(ctx context.Context, token string) error {
	inv, err := s.invite(ctx, s.read(), token)
	if err == nil && inv.AcceptedAt != nil {
		return ErrInviteAlreadyAccepted
	}
	return err
}

// AcceptInviteForUser is AcceptInvite for auth.InviteAcceptor.
func (s *Service) AcceptInviteForUser(ctx context.Context, userID int64, token string) error {
	_, err := s.AcceptInvite(ctx, userID, token)
	return err
}

// AcceptInvite joins the household. An invite works once; its user can open
// the same link again while they are still a member.
func (s *Service) AcceptInvite(ctx context.Context, userID int64, token string) (*Joined, error) {
	var out Joined
	err := s.write(ctx, func(st store) error {
		inv, err := s.invite(ctx, st, token)
		if err != nil {
			return err
		}
		if out.Household, err = st.GetByID(ctx, inv.HouseholdID); err != nil {
			if errors.Is(err, repository.ErrNotFound) {
				return ErrInviteNotFound
			}
			return err
		}
		if inv.AcceptedAt != nil {
			if inv.AcceptedBy == nil || *inv.AcceptedBy != userID {
				return ErrInviteAlreadyAccepted
			}
			out.Member, err = st.member(ctx, userID)
			if errors.Is(err, service.ErrNoHousehold) || (err == nil && out.Member.HouseholdID != inv.HouseholdID) {
				return ErrInviteAlreadyAccepted
			}
			return err
		}
		out.Member = &model.HouseholdMember{HouseholdID: inv.HouseholdID, UserID: userID, Role: inv.Role, JoinedAt: s.now()}
		if err := st.join(ctx, out.Member); err != nil {
			return err
		}
		if err := st.UseInvite(ctx, inv.ID, userID, s.now()); err != nil {
			if errors.Is(err, repository.ErrNotFound) {
				return ErrInviteAlreadyAccepted
			}
			return fmt.Errorf("mark invite accepted: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ListShares returns who sees one of the user's accounts.
func (s *Service) ListShares(ctx context.Context, userID, accountID int64) ([]model.AccountShare, error) {
	if err := s.requireAccount(ctx, userID, accountID); err != nil {
		return nil, err
	}
	return s.read().SharesOfAccount(ctx, accountID)
}

// SetShare decides what the user's household sees of one of their accounts.
// It returns nil when the account is private. The caller names the household
// they saw, so an old page cannot share with other people.
func (s *Service) SetShare(ctx context.Context, userID, accountID, seen int64, visibility string) (*model.AccountShare, error) {
	if err := s.requireAccount(ctx, userID, accountID); err != nil {
		return nil, err
	}
	var share *model.AccountShare
	err := s.write(ctx, func(st store) error {
		m, err := st.KeepMember(ctx, userID)
		if errors.Is(err, repository.ErrNotFound) {
			return service.ErrNoHousehold
		}
		if err != nil {
			return err
		}
		if m.HouseholdID != seen {
			return ErrChanged
		}
		switch visibility {
		case model.VisibilityPrivate:
			return st.Unshare(ctx, accountID, m.HouseholdID)
		case model.VisibilityReportsOnly, model.VisibilityFullRead:
			share, err = st.Share(ctx, accountID, m.HouseholdID, visibility)
			return err
		default:
			return ErrInvalidVisibility
		}
	})
	return share, err
}

// AccountVisibilities lists the user's visible accounts with what their
// household sees of each. It is the settings table's one read.
func (s *Service) AccountVisibilities(ctx context.Context, userID int64) ([]repository.AccountVisibility, error) {
	st := s.read()
	m, err := st.member(ctx, userID)
	if err != nil {
		return nil, err
	}
	return st.MyAccountVisibilities(ctx, userID, m.HouseholdID)
}

// AccountLedger is one page of the ledger of a household account whose
// transactions the reader may see, read-only. Every other account (reports-only,
// private, hidden, another household's or nonexistent) reads as not found.
type AccountLedger struct {
	Data   []model.Transaction `json:"data"`
	Total  int64               `json:"total"`
	Limit  int                 `json:"limit"`
	Offset int                 `json:"offset"`
}

// AccountLedger returns one page of an account's entries for a household
// member when the household book lists its transactions. It reads the ledger
// directly and changes nothing.
func (s *Service) AccountLedger(ctx context.Context, userID, accountID int64, limit, offset int) (*AccountLedger, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	book, err := s.Book(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !book.Lists(accountID) {
		return nil, ErrAccountNotVisible
	}
	rows, total, err := repository.NewHouseholdRepository(s.db).AccountLedger(ctx, accountID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("read account ledger: %w", err)
	}
	book.HideUnlistedFixedAssets(rows)
	if rows == nil {
		rows = []model.Transaction{}
	}
	return &AccountLedger{Data: rows, Total: total, Limit: limit, Offset: offset}, nil
}

func (s *Service) requireAccount(ctx context.Context, userID, accountID int64) error {
	_, err := repository.NewAccountRepository(s.db).GetByID(ctx, userID, accountID)
	if errors.Is(err, repository.ErrNotFound) {
		return ErrAccountNotOwned
	}
	return err
}

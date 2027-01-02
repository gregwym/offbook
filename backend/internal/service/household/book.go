package household

import (
	"context"
	"fmt"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// Book is what the user's household shares: every share counts in the numbers
// and in every breakdown of them (Balances), while single transactions are
// shown only from the user's own accounts and fully visible ones (Listed). It
// reports in the owner's currency. This is the only place that decides what one
// member sees of another's accounts.
func (s *Service) Book(ctx context.Context, userID int64) (repository.Book, error) {
	st := s.read()
	me, err := st.member(ctx, userID)
	if err != nil {
		return repository.Book{}, err
	}
	members, err := st.Members(ctx, me.HouseholdID)
	if err != nil {
		return repository.Book{}, fmt.Errorf("list members: %w", err)
	}
	shares, err := st.Shares(ctx, me.HouseholdID)
	if err != nil {
		return repository.Book{}, fmt.Errorf("list shares: %w", err)
	}
	var balances, listed []int64
	for _, share := range shares {
		balances = append(balances, share.AccountID)
		if share.UserID == userID || share.Visibility == model.VisibilityFullRead {
			listed = append(listed, share.AccountID)
		}
	}
	return repository.Book{
		Plans:      repository.HouseholdOwner(me.HouseholdID),
		CurrencyOf: members[0].UserID, // the owner is listed first
		Balances:   repository.Accounts(balances...),
		Listed:     repository.Accounts(listed...),
		ReadOnly:   me.Role == model.RoleViewOnly,
		Shared:     true,
		ReaderID:   userID,
	}, nil
}

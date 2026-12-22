package household

import (
	"context"
	"errors"
	"fmt"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

// Book is what the user's household shares: the balances of every shared
// account, and the transactions of those shared in full. It reports in the
// owner's currency. This is the only place that decides what one member sees
// of another's accounts.
func (s *Service) Book(ctx context.Context, userID int64) (repository.Book, error) {
	st := s.read()
	me, err := st.MemberByUser(ctx, userID)
	if errors.Is(err, repository.ErrNotFound) {
		return repository.Book{}, service.ErrNoHousehold
	}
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
	var balances, flows []int64
	for _, share := range shares {
		balances = append(balances, share.AccountID)
		if share.Visibility == model.VisibilityBalanceAndTxns {
			flows = append(flows, share.AccountID)
		}
	}
	return repository.Book{
		Plans:      repository.HouseholdOwner(me.HouseholdID),
		CurrencyOf: members[0].UserID, // the owner is listed first
		Balances:   repository.Accounts(balances...),
		Flows:      repository.Accounts(flows...),
		ReadOnly:   me.Role == model.RoleViewOnly,
	}, nil
}

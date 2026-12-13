package router

import (
	"context"
	"errors"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

type mcpGrants struct{ keys *auth.MCPKeyService }

func (g mcpGrants) Resolve(ctx context.Context, token string) (mcpserver.Grant, error) {
	grant, err := g.keys.Authenticate(ctx, token)
	if errors.Is(err, auth.ErrInvalidCredentials) {
		err = mcpserver.ErrInvalidCredential
	}
	if err != nil {
		return mcpserver.Grant{}, err
	}
	ledger := mcpserver.Ledger{UserID: grant.UserID}
	if grant.HouseholdID != nil {
		ledger.HouseholdID = *grant.HouseholdID
	}
	return mcpserver.Grant{KeyHash: grant.KeyHash, CredentialID: grant.UserID, Ledger: ledger, Kind: grant.Kind}, nil
}

func (g mcpGrants) Authorize(ctx context.Context, grant mcpserver.Grant) error {
	var err error
	if grant.Kind != model.MCPReport {
		err = g.keys.CheckUserKey(ctx, grant.Kind, grant.Ledger.UserID, grant.Ledger.HouseholdID, grant.KeyHash)
	} else {
		err = g.keys.CheckReadBook(ctx, grant.Ledger.UserID, grant.Ledger.HouseholdID, grant.KeyHash)
	}
	if errors.Is(err, auth.ErrInvalidCredentials) {
		return mcpserver.ErrNotAllowed
	}
	return err
}

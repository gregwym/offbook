package household

import "github.com/gregwym/offbook/backend/internal/service"

// Domain errors. Handlers map these to HTTP status codes; tests use errors.Is.
var (
	ErrHouseholdNotFound     = service.NewInputError("household not found")
	ErrInviteNotFound        = service.NewInputError("invite not found")
	ErrInviteExpired         = service.NewInputError("invite expired")
	ErrInviteAlreadyAccepted = service.NewInputError("invite already accepted")

	ErrEmptyName            = service.NewInputError("name must not be empty")
	ErrInvalidRole          = service.NewInputError("invalid role")
	ErrInvalidGrace         = service.NewInputError("grace_period_days must be >= 0")
	ErrInvalidVisibility    = service.NewInputError("invalid visibility")
	ErrCannotPromoteToOwner = service.NewInputError("cannot promote to owner; use transfer-owner")

	// Lifecycle / authorization
	ErrForbidden        = service.NewInputError("forbidden")
	ErrNotMember        = service.NewInputError("not a member of this household")
	ErrAlreadyMember    = service.NewInputError("already a member of a household")
	ErrLastOwner        = service.NewInputError("cannot leave: you are the last owner")
	ErrAccountNotOwned  = service.NewInputError("account does not belong to user")
	ErrInstanceNotReady = service.NewInputError("instance not configured")
	ErrCannotModifySelf = service.NewInputError("cannot modify your own membership through owner actions; use Leave")
	ErrMemberNotFound   = service.NewInputError("member not found in this household")
	ErrTxUnavailable    = service.NewInputError("transactional operations require WithDB wiring")
)

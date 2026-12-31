package household

import "github.com/gregwym/offbook/backend/internal/service"

// Domain errors. Handlers map these to HTTP status codes; tests use errors.Is.
var (
	ErrInviteNotFound        = service.NewInputError("invite not found")
	ErrInviteExpired         = service.NewInputError("invite expired")
	ErrInviteAlreadyAccepted = service.NewInputError("invite already accepted")

	ErrEmptyName            = service.NewInputError("name must not be empty")
	ErrInvalidRole          = service.NewInputError("invalid role")
	ErrInvalidVisibility    = service.NewInputError("invalid visibility; refresh the page and choose a sharing level again")
	ErrCannotPromoteToOwner = service.NewInputError("cannot promote to owner; use transfer-owner")

	// ErrChanged answers a page that still shows a household the person has
	// left since.
	ErrChanged = service.NewInputError("your household has changed; reload the page")

	ErrForbidden       = service.NewInputError("forbidden")
	ErrAlreadyMember   = service.NewInputError("already a member of a household")
	ErrLastOwner       = service.NewInputError("the owner cannot leave; transfer ownership or dissolve the household")
	ErrAccountNotOwned = service.NewInputError("account does not belong to user")
	// ErrAccountNotVisible answers a household ledger read for an account
	// that is not fully visible in the caller's household. It reads as not
	// found, never as a different level the caller may probe.
	ErrAccountNotVisible = service.NewInputError("not found")
	ErrCannotModifySelf  = service.NewInputError("cannot modify your own membership through owner actions; use Leave")
	ErrMemberNotFound    = service.NewInputError("member not found in this household")
)

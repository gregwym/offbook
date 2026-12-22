package household

import "github.com/gregwym/offbook/backend/internal/service"

// Domain errors. Handlers map these to HTTP status codes; tests use errors.Is.
var (
	ErrInviteNotFound        = service.NewInputError("invite not found")
	ErrInviteExpired         = service.NewInputError("invite expired")
	ErrInviteAlreadyAccepted = service.NewInputError("invite already accepted")

	ErrEmptyName            = service.NewInputError("name must not be empty")
	ErrInvalidRole          = service.NewInputError("invalid role")
	ErrInvalidVisibility    = service.NewInputError("invalid visibility")
	ErrCannotPromoteToOwner = service.NewInputError("cannot promote to owner; use transfer-owner")

	ErrForbidden        = service.NewInputError("forbidden")
	ErrNotMember        = service.NewInputError("not a member of this household")
	ErrAlreadyMember    = service.NewInputError("already a member of a household")
	ErrLastOwner        = service.NewInputError("the owner cannot leave; transfer ownership or dissolve the household")
	ErrAccountNotOwned  = service.NewInputError("account does not belong to user")
	ErrCannotModifySelf = service.NewInputError("cannot modify your own membership through owner actions; use Leave")
	ErrMemberNotFound   = service.NewInputError("member not found in this household")
)

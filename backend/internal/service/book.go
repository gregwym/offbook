package service

import (
	"context"

	"github.com/gregwym/offbook/backend/internal/repository"
)

// ErrNoHousehold is returned when a user without a household asks for one.
var ErrNoHousehold = inputError("you are not in a household")

// BookOf finds the book a user's household shares, or ErrNoHousehold.
type BookOf func(ctx context.Context, userID int64) (repository.Book, error)

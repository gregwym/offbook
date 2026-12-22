package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

// Books finds which book a report or plan request is about. ?scope=household
// asks for the part the caller's household shares; without it the caller
// works on their own book.
type Books struct{ household service.BookOf }

func NewBooks(household service.BookOf) Books { return Books{household: household} }

// read returns the book to report on. When ok is false the response is written.
func (b Books) read(c *gin.Context) (book repository.Book, ok bool) {
	ctx := c.Request.Context()
	switch c.Query("scope") {
	case "", model.ScopePersonal:
		return repository.PersonalBook(auth.MustUserID(ctx)), true
	case model.ScopeHousehold:
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "scope must be personal or household", "code": "INVALID_SCOPE"})
		return repository.Book{}, false
	}
	book, err := b.household(ctx, auth.MustUserID(ctx))
	switch {
	case errors.Is(err, service.ErrNoHousehold):
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error(), "code": "NO_HOUSEHOLD"})
	case err != nil:
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
	}
	return book, err == nil
}

// edit is read for a request that changes the book's budgets or goals.
func (b Books) edit(c *gin.Context) (repository.Book, bool) {
	book, ok := b.read(c)
	if ok && book.ReadOnly {
		c.JSON(http.StatusForbidden, gin.H{"error": "you can view this household but not change it", "code": "FORBIDDEN"})
		return book, false
	}
	return book, ok
}

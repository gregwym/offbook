// Package apierror is the one rule for unexpected server failures: the owner
// gets a fixed sentence that says what happened and what to do, while the cause
// is logged without the record values it may quote.
package apierror

import (
	"errors"
	"log"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/gregwym/offbook/backend/internal/db"
)

// InternalMessage is shown when work did not finish because of an internal
// failure. It names no database, SQL, table, constraint or Go type.
const InternalMessage = "That did not finish. Please try again."

// Log writes the cause of a failure without any record values.
func Log(event string, err error) {
	log.Printf("%s: %v", event, db.WithoutValues(err))
}

// Abort writes the one internal failure response without logging a cause.
func Abort(c *gin.Context) {
	c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": InternalMessage, "code": "INTERNAL"})
}

// Internal aborts the request with the fixed message and logs the cause.
func Internal(c *gin.Context, err error) {
	Log("request "+c.Request.Method+" "+c.Request.URL.Path, err)
	Abort(c)
}

// PublicMessage returns err's own message when it is written for the owner, or
// InternalMessage when it is a database error that may quote records.
func PublicMessage(err error) string {
	if err == nil {
		return ""
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		return InternalMessage
	}
	return err.Error()
}

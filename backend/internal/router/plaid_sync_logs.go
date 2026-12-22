package router

import (
	"log"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/logging"
)

func plaidSyncRequest(c *gin.Context) bool {
	return c.Request.Method == http.MethodPost && c.FullPath() == "/api/v1/plaid/items/:item_id/sync"
}

func requestRecovery() gin.HandlerFunc {
	standard := gin.Recovery()
	private := gin.RecoveryWithWriter(nil, func(c *gin.Context, _ any) {
		log.Print("plaid sync: source=manual error=panic")
		c.AbortWithStatus(http.StatusInternalServerError)
	})
	return func(c *gin.Context) {
		if plaidSyncRequest(c) {
			c.Request = c.Request.WithContext(logging.WithPrivateLogs(c.Request.Context()))
			private(c)
			return
		}
		standard(c)
	}
}

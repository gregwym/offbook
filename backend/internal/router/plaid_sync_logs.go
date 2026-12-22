package router

import (
	"log"
	"net/http"

	"github.com/gin-gonic/gin"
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
			private(c)
			return
		}
		standard(c)
	}
}

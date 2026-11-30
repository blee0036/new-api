package middleware

import (
	"github.com/QuantumNous/new-api/pkg/trafficaudit"

	"github.com/gin-gonic/gin"
)

// TrafficAudit writes the request to the traffic audit files when the audit
// is on. Place it right after authentication on every route that relays to an
// upstream, before anything rewrites the request body.
func TrafficAudit() gin.HandlerFunc {
	return func(c *gin.Context) {
		recorder := trafficaudit.Begin(c)
		c.Next()
		recorder.Finish(c)
	}
}

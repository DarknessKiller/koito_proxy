package admin

import (
	"koito_proxy/internal/service"

	"github.com/gin-gonic/gin"
)

func RegisterRoutes(group *gin.RouterGroup, ruleService *service.RuleService, middleware ...gin.HandlerFunc) {
	group.Use(securityHeaders())
	group.Use(middleware...)

	h := NewHandler(ruleService)

	group.GET("/check", h.CheckAuth)
	group.GET("/rules", h.ListRules)
	group.GET("/rules/:id", h.GetRule)
	group.POST("/rules", h.CreateRule)
	group.PUT("/rules/:id", h.UpdateRule)
	group.DELETE("/rules/:id", h.DeleteRule)
	group.GET("/ui", UIHandler)
}

func securityHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("X-Frame-Options", "DENY")
		c.Header("Content-Security-Policy", "frame-ancestors 'none'")
		c.Header("X-Content-Type-Options", "nosniff")
		c.Next()
	}
}

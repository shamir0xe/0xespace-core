package user

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/shamir0xe/0xespace-core/internal/httpx"
)

const currentUserKey = "current_user"

// SetCurrent stores the authenticated user on the request context.
func SetCurrent(c *gin.Context, u *User) { c.Set(currentUserKey, u) }

// Current returns the authenticated user, or nil outside authenticated routes.
func Current(c *gin.Context) *User {
	u, _ := c.Get(currentUserKey)
	cu, _ := u.(*User)
	return cu
}

type Handler struct{}

func NewHandler() *Handler { return &Handler{} }

// Register mounts the user routes; authed must authenticate the request.
func (h *Handler) Register(rg *gin.RouterGroup, authed gin.HandlerFunc) {
	g := rg.Group("/users", authed)
	g.GET("/me", h.me)
}

func (h *Handler) me(c *gin.Context) {
	u := Current(c)
	if u == nil {
		httpx.Abort(c, httpx.ErrUnauthorized)
		return
	}
	c.JSON(http.StatusOK, u.Public())
}

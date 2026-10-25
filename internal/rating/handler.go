package rating

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/shamir0xe/0xe-space-api/internal/httpx"
	"github.com/shamir0xe/0xe-space-api/internal/user"
)

// ExistsFunc reports whether the rated item exists.
type ExistsFunc func(ctx context.Context, id string) (bool, error)

// Handler serves PUT/DELETE <item>/:id/rating for one item type.
type Handler struct {
	repo   *Repository
	typ    Type
	exists ExistsFunc
}

func NewHandler(repo *Repository, t Type, exists ExistsFunc) *Handler {
	return &Handler{repo: repo, typ: t, exists: exists}
}

// Put sets the current user's rating and returns the item's new stats.
func (h *Handler) Put(c *gin.Context) {
	var req struct {
		Value int `json:"value" binding:"required"`
	}
	if !httpx.BindJSON(c, &req) {
		return
	}
	id, u, ok := h.target(c)
	if !ok {
		return
	}
	err := h.repo.Set(c.Request.Context(), u.ID, h.typ, id, req.Value)
	if errors.Is(err, ErrInvalidValue) {
		httpx.Abort(c, httpx.NewError(http.StatusBadRequest, "validation_failed", err.Error()))
		return
	}
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	h.respondStats(c, id, u.ID)
}

// Delete removes the current user's rating and returns the item's new stats.
func (h *Handler) Delete(c *gin.Context) {
	id, u, ok := h.target(c)
	if !ok {
		return
	}
	if err := h.repo.Delete(c.Request.Context(), u.ID, h.typ, id); err != nil {
		httpx.Abort(c, err)
		return
	}
	h.respondStats(c, id, u.ID)
}

func (h *Handler) target(c *gin.Context) (string, *user.User, bool) {
	u := user.Current(c)
	if u == nil {
		httpx.Abort(c, httpx.ErrUnauthorized)
		return "", nil, false
	}
	id := c.Param("id")
	found, err := h.exists(c.Request.Context(), id)
	if err != nil {
		httpx.Abort(c, err)
		return "", nil, false
	}
	if !found {
		httpx.Abort(c, httpx.ErrNotFound)
		return "", nil, false
	}
	return id, u, true
}

func (h *Handler) respondStats(c *gin.Context, id, viewerID string) {
	stats, err := h.repo.StatsFor(c.Request.Context(), h.typ, []string{id}, viewerID)
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	c.JSON(http.StatusOK, stats[id])
}

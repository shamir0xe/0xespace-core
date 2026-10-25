package comment

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/shamir0xe/0xe-space-api/internal/httpx"
	"github.com/shamir0xe/0xe-space-api/internal/rating"
	"github.com/shamir0xe/0xe-space-api/internal/user"
)

type Handler struct {
	db         *gorm.DB
	comments   *Repository
	ratings    *rating.Repository
	postExists rating.ExistsFunc
}

func NewHandler(db *gorm.DB, postExists rating.ExistsFunc) *Handler {
	return &Handler{
		db:         db,
		comments:   NewRepository(db),
		ratings:    rating.NewRepository(db),
		postExists: postExists,
	}
}

// Middlewares used by Register.
type Middlewares struct {
	Auth         gin.HandlerFunc // requires a logged-in user
	OptionalAuth gin.HandlerFunc // identifies the user if a token is sent
	CreateLimit  gin.HandlerFunc // limits comment creation
}

func (h *Handler) Register(rg *gin.RouterGroup, mw Middlewares) {
	rg.GET("/posts/:id/comments", mw.OptionalAuth, h.list)
	rg.POST("/posts/:id/comments", mw.Auth, mw.CreateLimit, h.create)

	ratings := rating.NewHandler(h.ratings, rating.TypeComment, h.comments.Exists)
	g := rg.Group("/comments/:id", mw.Auth)
	g.PATCH("", h.update)
	g.DELETE("", h.delete)
	g.PUT("/rating", ratings.Put)
	g.DELETE("/rating", ratings.Delete)
}

func (h *Handler) list(c *gin.Context) {
	p, ok := httpx.BindPage(c)
	if !ok || !h.requirePost(c) {
		return
	}
	ctx := c.Request.Context()
	items, total, err := h.comments.ListForPost(ctx, c.Param("id"), p.Offset(), p.PageSize)
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	ids := make([]string, len(items))
	for i := range items {
		ids[i] = items[i].ID
	}
	stats, err := h.ratings.StatsFor(ctx, rating.TypeComment, ids, viewerID(c))
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	out := make([]Public, len(items))
	for i := range items {
		out[i] = items[i].Public(stats[items[i].ID])
	}
	c.JSON(http.StatusOK, httpx.NewPage(out, p, total))
}

func (h *Handler) create(c *gin.Context) {
	var req struct {
		Content string `json:"content" binding:"required"`
	}
	if !httpx.BindJSON(c, &req) || !h.requirePost(c) {
		return
	}
	content, err := normalizeContent(req.Content)
	if err != nil {
		httpx.Abort(c, toHTTP(err))
		return
	}
	cm := &Comment{Content: content, UserID: user.Current(c).ID, PostID: c.Param("id")}
	if err := h.comments.Create(c.Request.Context(), cm); err != nil {
		httpx.Abort(c, err)
		return
	}
	c.JSON(http.StatusCreated, cm.Public(rating.Stats{}))
}

// update lets the author edit their own comment.
func (h *Handler) update(c *gin.Context) {
	var req struct {
		Content string `json:"content" binding:"required"`
	}
	if !httpx.BindJSON(c, &req) {
		return
	}
	cm, ok := h.load(c)
	if !ok {
		return
	}
	u := user.Current(c)
	if cm.UserID != u.ID {
		httpx.Abort(c, httpx.ErrForbidden)
		return
	}
	content, err := normalizeContent(req.Content)
	if err != nil {
		httpx.Abort(c, toHTTP(err))
		return
	}
	ctx := c.Request.Context()
	if err := h.comments.UpdateContent(ctx, cm, content); err != nil {
		httpx.Abort(c, err)
		return
	}
	stats, err := h.ratings.StatsFor(ctx, rating.TypeComment, []string{cm.ID}, u.ID)
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	c.JSON(http.StatusOK, cm.Public(stats[cm.ID]))
}

// delete lets the author or an admin remove a comment.
func (h *Handler) delete(c *gin.Context) {
	cm, ok := h.load(c)
	if !ok {
		return
	}
	if u := user.Current(c); cm.UserID != u.ID && !u.IsAdmin {
		httpx.Abort(c, httpx.ErrForbidden)
		return
	}
	err := h.db.Transaction(func(tx *gorm.DB) error {
		return h.comments.WithTx(tx).Delete(c.Request.Context(), cm.ID)
	})
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *Handler) load(c *gin.Context) (*Comment, bool) {
	cm, err := h.comments.FindByID(c.Request.Context(), c.Param("id"))
	if err != nil {
		httpx.Abort(c, toHTTP(err))
		return nil, false
	}
	return cm, true
}

func (h *Handler) requirePost(c *gin.Context) bool {
	found, err := h.postExists(c.Request.Context(), c.Param("id"))
	if err != nil {
		httpx.Abort(c, err)
		return false
	}
	if !found {
		httpx.Abort(c, httpx.NewError(http.StatusNotFound, httpx.ErrNotFound.Code, "post not found"))
		return false
	}
	return true
}

func viewerID(c *gin.Context) string {
	if u := user.Current(c); u != nil {
		return u.ID
	}
	return ""
}

func toHTTP(err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return httpx.NewError(http.StatusNotFound, httpx.ErrNotFound.Code, err.Error())
	case errors.Is(err, ErrInvalidContent):
		return httpx.NewError(http.StatusBadRequest, "validation_failed", err.Error())
	}
	return err
}

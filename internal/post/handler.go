package post

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/shamir0xe/0xespace-core/internal/httpx"
	"github.com/shamir0xe/0xespace-core/internal/rating"
	"github.com/shamir0xe/0xespace-core/internal/user"
)

type Handler struct {
	db      *gorm.DB
	posts   *Repository
	ratings *rating.Repository
}

func NewHandler(db *gorm.DB) *Handler {
	return &Handler{db: db, posts: NewRepository(db), ratings: rating.NewRepository(db)}
}

// Exists reports whether a post exists (used by comments and ratings).
func (h *Handler) Exists() rating.ExistsFunc { return h.posts.Exists }

// Middlewares used by Register.
type Middlewares struct {
	Auth         gin.HandlerFunc // requires a logged-in user
	OptionalAuth gin.HandlerFunc // identifies the user if a token is sent
	Admin        gin.HandlerFunc // requires an admin; runs after Auth
}

func (h *Handler) Register(rg *gin.RouterGroup, mw Middlewares) {
	rg.GET("/posts", h.list)
	rg.GET("/posts/:id", mw.OptionalAuth, h.get)
	rg.POST("/posts", mw.Auth, mw.Admin, h.create)
	rg.PATCH("/posts/:id", mw.Auth, mw.Admin, h.update)
	rg.DELETE("/posts/:id", mw.Auth, mw.Admin, h.delete)

	ratings := rating.NewHandler(h.ratings, rating.TypePost, h.posts.Exists)
	rg.PUT("/posts/:id/rating", mw.Auth, ratings.Put)
	rg.DELETE("/posts/:id/rating", mw.Auth, ratings.Delete)
}

func (h *Handler) list(c *gin.Context) {
	p, ok := httpx.BindPage(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	items, total, err := h.posts.List(ctx, p.Offset(), p.PageSize)
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	ids := make([]string, len(items))
	for i := range items {
		ids[i] = items[i].ID
	}
	stats, err := h.ratings.StatsFor(ctx, rating.TypePost, ids, "")
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	out := make([]Summary, len(items))
	for i := range items {
		out[i] = items[i].Summary(stats[items[i].ID])
	}
	c.JSON(http.StatusOK, httpx.NewPage(out, p, total))
}

func (h *Handler) get(c *gin.Context) {
	p, ok := h.load(c)
	if !ok {
		return
	}
	h.respond(c, http.StatusOK, p)
}

func (h *Handler) create(c *gin.Context) {
	var req struct {
		Title   string `json:"title" binding:"required"`
		Content string `json:"content" binding:"required"`
	}
	if !httpx.BindJSON(c, &req) {
		return
	}
	title, err := normalizeTitle(req.Title)
	if err == nil {
		err = validateContent(req.Content)
	}
	if err != nil {
		httpx.Abort(c, toHTTP(err))
		return
	}
	p := &Post{Title: title, Content: req.Content, UserID: user.Current(c).ID}
	if err := h.posts.Create(c.Request.Context(), p); err != nil {
		httpx.Abort(c, err)
		return
	}
	c.JSON(http.StatusCreated, p.Public(rating.Stats{}))
}

func (h *Handler) update(c *gin.Context) {
	var req struct {
		Title   *string `json:"title"`
		Content *string `json:"content"`
	}
	if !httpx.BindJSON(c, &req) {
		return
	}
	fields := map[string]any{}
	if req.Title != nil {
		title, err := normalizeTitle(*req.Title)
		if err != nil {
			httpx.Abort(c, toHTTP(err))
			return
		}
		fields["title"] = title
	}
	if req.Content != nil {
		if err := validateContent(*req.Content); err != nil {
			httpx.Abort(c, toHTTP(err))
			return
		}
		fields["content"] = *req.Content
	}
	if len(fields) == 0 {
		httpx.Abort(c, httpx.NewError(http.StatusBadRequest, "validation_failed", "nothing to update: send title and/or content"))
		return
	}

	p, ok := h.load(c)
	if !ok {
		return
	}
	if err := h.posts.Update(c.Request.Context(), p, fields); err != nil {
		httpx.Abort(c, err)
		return
	}
	h.respond(c, http.StatusOK, p)
}

func (h *Handler) delete(c *gin.Context) {
	p, ok := h.load(c)
	if !ok {
		return
	}
	err := h.db.Transaction(func(tx *gorm.DB) error {
		return h.posts.WithTx(tx).Delete(c.Request.Context(), p.ID)
	})
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *Handler) load(c *gin.Context) (*Post, bool) {
	p, err := h.posts.FindByID(c.Request.Context(), c.Param("id"))
	if err != nil {
		httpx.Abort(c, toHTTP(err))
		return nil, false
	}
	return p, true
}

func (h *Handler) respond(c *gin.Context, status int, p *Post) {
	viewer := ""
	if u := user.Current(c); u != nil {
		viewer = u.ID
	}
	stats, err := h.ratings.StatsFor(c.Request.Context(), rating.TypePost, []string{p.ID}, viewer)
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	c.JSON(status, p.Public(stats[p.ID]))
}

func toHTTP(err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return httpx.NewError(http.StatusNotFound, httpx.ErrNotFound.Code, err.Error())
	case errors.Is(err, ErrInvalidTitle), errors.Is(err, ErrInvalidContent):
		return httpx.NewError(http.StatusBadRequest, "validation_failed", err.Error())
	}
	return err
}

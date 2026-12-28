package lobby

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/shamir0xe/0xespace-core/internal/httpx"
	"github.com/shamir0xe/0xespace-core/internal/user"
)

const (
	defaultMessagePage = 50
	maxMessagePage     = 100
)

// Event names sent on the streams.
const (
	EventMessage = "message" // lobby stream: the message; user stream: {lobby, message_id, author}
	EventClosed  = "closed"  // {lobby}
	EventInvited = "invited" // user stream: {lobby, by}
)

type Handler struct {
	db    *gorm.DB
	repo  *Repository
	users *user.Repository
	hub   *Hub
}

// NewHandler serves the lobby routes; hub.Close ends every open stream.
func NewHandler(db *gorm.DB, hub *Hub) *Handler {
	return &Handler{db: db, repo: NewRepository(db), users: user.NewRepository(db), hub: hub}
}

// Middlewares used by Register.
type Middlewares struct {
	Auth         gin.HandlerFunc // requires a logged-in user
	OptionalAuth gin.HandlerFunc // identifies the user if a token is sent
	MessageLimit gin.HandlerFunc // limits posting messages
}

func (h *Handler) Register(rg *gin.RouterGroup, mw Middlewares) {
	rg.GET("/lobbies", mw.OptionalAuth, h.list)
	rg.POST("/lobbies", mw.Auth, h.create)
	rg.GET("/lobbies/unread", mw.Auth, h.unread)
	rg.GET("/lobbies/events", mw.Auth, h.userEvents)

	g := rg.Group("/lobbies/:name")
	g.GET("", mw.OptionalAuth, h.get)
	g.POST("/join", mw.Auth, h.join)
	g.POST("/leave", mw.Auth, h.leave)
	g.POST("/invites", mw.Auth, h.invite)
	g.POST("/close", mw.Auth, h.close)
	g.GET("/members", mw.OptionalAuth, h.members)
	g.GET("/messages", mw.OptionalAuth, h.messages)
	g.POST("/messages", mw.Auth, mw.MessageLimit, h.postMessage)
	g.POST("/read", mw.Auth, h.markRead)
	g.GET("/events", mw.OptionalAuth, h.lobbyEvents)
}

func (h *Handler) list(c *gin.Context) {
	p, ok := httpx.BindPage(c)
	if !ok {
		return
	}
	viewer := viewerID(c)
	mine := c.Query("mine") == "true"
	if mine && viewer == "" {
		httpx.Abort(c, httpx.ErrUnauthorized)
		return
	}
	items, total, err := h.repo.Visible(c.Request.Context(), viewer, mine, p.Offset(), p.PageSize)
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	out, err := h.publics(c, items)
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	c.JSON(http.StatusOK, httpx.NewPage(out, p, total))
}

func (h *Handler) create(c *gin.Context) {
	var req struct {
		Name      string `json:"name" binding:"required"`
		IsPrivate bool   `json:"is_private"`
	}
	if !httpx.BindJSON(c, &req) {
		return
	}
	name, err := NormalizeName(req.Name)
	if err != nil {
		httpx.Abort(c, toHTTP(err))
		return
	}
	l := &Lobby{Name: name, OwnerID: user.Current(c).ID, IsPrivate: req.IsPrivate}
	err = h.db.Transaction(func(tx *gorm.DB) error {
		return h.repo.WithTx(tx).Create(c.Request.Context(), l)
	})
	if err != nil {
		httpx.Abort(c, toHTTP(err))
		return
	}
	h.respond(c, http.StatusCreated, l)
}

// unread lists the viewer's lobbies with unread messages, most recently active first.
func (h *Handler) unread(c *gin.Context) {
	ctx := c.Request.Context()
	u := user.Current(c)
	counts, err := h.repo.UnreadCounts(ctx, u.ID, nil)
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	ids := make([]string, 0, len(counts))
	for id := range counts {
		ids = append(ids, id)
	}
	lobbies, err := h.repo.LobbiesByIDs(ctx, ids)
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	type item struct {
		Name   string `json:"name"`
		Unread int64  `json:"unread"`
	}
	out := make([]item, len(lobbies))
	var total int64
	for i, l := range lobbies {
		out[i] = item{Name: l.Name, Unread: counts[l.ID]}
		total += counts[l.ID]
	}
	c.JSON(http.StatusOK, gin.H{"items": out, "total": total})
}

func (h *Handler) get(c *gin.Context) {
	l, _, ok := h.load(c)
	if !ok {
		return
	}
	h.respond(c, http.StatusOK, l)
}

func (h *Handler) join(c *gin.Context) {
	l, m, ok := h.load(c)
	if !ok {
		return
	}
	if m == nil {
		switch {
		case l.Closed():
			httpx.Abort(c, toHTTP(ErrClosed))
			return
		case l.IsPrivate:
			httpx.Abort(c, toHTTP(ErrNotPublic))
			return
		}
		ctx := c.Request.Context()
		// Joining starts with the history read: only later messages are new.
		latest, err := h.repo.LatestMessageID(ctx, l.ID)
		if err == nil {
			err = h.repo.AddMember(ctx, l.ID, user.Current(c).ID, latest)
		}
		if err != nil {
			httpx.Abort(c, err)
			return
		}
	}
	h.respond(c, http.StatusOK, l)
}

func (h *Handler) leave(c *gin.Context) {
	l, m, ok := h.load(c)
	if !ok {
		return
	}
	if m == nil {
		httpx.Abort(c, toHTTP(ErrNotMember))
		return
	}
	if l.OwnerID == m.UserID {
		httpx.Abort(c, toHTTP(ErrOwnerLeaving))
		return
	}
	if err := h.repo.RemoveMember(c.Request.Context(), l.ID, m.UserID); err != nil {
		httpx.Abort(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *Handler) invite(c *gin.Context) {
	var req struct {
		Username string `json:"username" binding:"required"`
	}
	if !httpx.BindJSON(c, &req) {
		return
	}
	l, _, ok := h.load(c)
	if !ok || !h.requireManager(c, l) {
		return
	}
	switch {
	case l.Closed():
		httpx.Abort(c, toHTTP(ErrClosed))
		return
	case !l.IsPrivate:
		httpx.Abort(c, toHTTP(ErrNotPrivate))
		return
	}
	ctx := c.Request.Context()
	invitee, err := h.users.FindByUsername(ctx, req.Username)
	if errors.Is(err, user.ErrNotFound) {
		httpx.Abort(c, httpx.NewError(http.StatusNotFound, httpx.ErrNotFound.Code, "user not found"))
		return
	}
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	existing, err := h.repo.Membership(ctx, l.ID, invitee.ID)
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	if existing == nil {
		// Nothing read yet, so the history shows up as unread for the invitee.
		if err := h.repo.AddMember(ctx, l.ID, invitee.ID, ""); err != nil {
			httpx.Abort(c, err)
			return
		}
		h.hub.PublishUsers([]string{invitee.ID}, Event{Name: EventInvited, Data: gin.H{
			"lobby": l.Name, "by": user.Current(c).Username,
		}})
	}
	c.JSON(http.StatusOK, gin.H{"lobby": l.Name, "username": invitee.Username})
}

func (h *Handler) close(c *gin.Context) {
	l, _, ok := h.load(c)
	if !ok || !h.requireManager(c, l) {
		return
	}
	ctx := c.Request.Context()
	if err := h.repo.Close(ctx, l); err != nil {
		httpx.Abort(c, toHTTP(err))
		return
	}
	ev := Event{Name: EventClosed, Data: gin.H{"lobby": l.Name}}
	h.hub.PublishLobby(l.ID, ev)
	if ids, err := h.repo.MemberIDs(ctx, l.ID); err == nil {
		h.hub.PublishUsers(ids, ev)
	} else {
		_ = c.Error(err)
	}
	h.respond(c, http.StatusOK, l)
}

func (h *Handler) members(c *gin.Context) {
	p, ok := httpx.BindPage(c)
	if !ok {
		return
	}
	l, _, ok := h.load(c)
	if !ok {
		return
	}
	items, total, err := h.repo.Members(c.Request.Context(), l.ID, p.Offset(), p.PageSize)
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	out := make([]PublicMember, len(items))
	for i, m := range items {
		role := RoleMember
		if m.UserID == l.OwnerID {
			role = RoleOwner
		}
		out[i] = PublicMember{Author: m.User.Author(), Role: role, JoinedAt: m.JoinedAt}
	}
	c.JSON(http.StatusOK, httpx.NewPage(out, p, total))
}

func (h *Handler) messages(c *gin.Context) {
	before, after := c.Query("before"), c.Query("after")
	if (before != "" && !validCursor(before)) || (after != "" && !validCursor(after)) {
		httpx.Abort(c, toHTTP(ErrInvalidCursor))
		return
	}
	limit := defaultMessagePage
	if v := c.Query("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxMessagePage {
			httpx.Abort(c, httpx.NewError(http.StatusBadRequest, httpx.ErrInvalidRequest.Code, "limit must be between 1 and 100"))
			return
		}
		limit = n
	}
	l, _, ok := h.load(c)
	if !ok {
		return
	}
	items, more, err := h.repo.Messages(c.Request.Context(), l.ID, before, after, limit)
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	out := make([]PublicMessage, len(items))
	for i := range items {
		out[i] = items[i].Public(l.Name)
	}
	c.JSON(http.StatusOK, gin.H{"items": out, "has_more": more})
}

func (h *Handler) postMessage(c *gin.Context) {
	var req struct {
		Content string `json:"content" binding:"required"`
	}
	if !httpx.BindJSON(c, &req) {
		return
	}
	content, err := normalizeContent(req.Content)
	if err != nil {
		httpx.Abort(c, toHTTP(err))
		return
	}
	l, m, ok := h.load(c)
	if !ok {
		return
	}
	if m == nil {
		httpx.Abort(c, toHTTP(ErrNotMember))
		return
	}
	if l.Closed() {
		httpx.Abort(c, toHTTP(ErrClosed))
		return
	}
	ctx := c.Request.Context()
	msg := &Message{LobbyID: l.ID, UserID: m.UserID, Content: content, CreatedAt: time.Now().UTC()}
	err = h.db.Transaction(func(tx *gorm.DB) error {
		return h.repo.WithTx(tx).AddMessage(ctx, msg)
	})
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	pub := msg.Public(l.Name)
	h.hub.PublishLobby(l.ID, Event{Name: EventMessage, Data: pub})
	if ids, err := h.repo.MemberIDs(ctx, l.ID); err == nil {
		h.hub.PublishUsers(ids, Event{Name: EventMessage, Data: gin.H{
			"lobby": l.Name, "message_id": msg.ID, "author": pub.Author.Username,
		}})
	} else {
		_ = c.Error(err)
	}
	c.JSON(http.StatusCreated, pub)
}

// markRead moves the viewer's read marker to message_id, or to the latest message.
func (h *Handler) markRead(c *gin.Context) {
	var req struct {
		MessageID string `json:"message_id"`
	}
	if c.Request.ContentLength != 0 && !httpx.BindJSON(c, &req) {
		return
	}
	if req.MessageID != "" && !validCursor(req.MessageID) {
		httpx.Abort(c, toHTTP(ErrInvalidCursor))
		return
	}
	l, m, ok := h.load(c)
	if !ok {
		return
	}
	if m == nil {
		httpx.Abort(c, toHTTP(ErrNotMember))
		return
	}
	ctx := c.Request.Context()
	upTo := req.MessageID
	if upTo == "" {
		latest, err := h.repo.LatestMessageID(ctx, l.ID)
		if err != nil {
			httpx.Abort(c, err)
			return
		}
		upTo = latest
	}
	if upTo != "" {
		if err := h.repo.MarkRead(ctx, l.ID, m.UserID, upTo); err != nil {
			httpx.Abort(c, err)
			return
		}
	}
	c.Status(http.StatusNoContent)
}

// lobbyEvents streams a lobby's new messages to anyone who can read it.
func (h *Handler) lobbyEvents(c *gin.Context) {
	l, _, ok := h.load(c)
	if !ok {
		return
	}
	events, stop := h.hub.SubscribeLobby(l.ID)
	defer stop()
	stream(c, events)
}

// userEvents streams the notifications of the logged-in user.
func (h *Handler) userEvents(c *gin.Context) {
	events, stop := h.hub.SubscribeUser(user.Current(c).ID)
	defer stop()
	stream(c, events)
}

// load finds the lobby of the :name route and the viewer's membership.
// Private lobbies are reported as not found to anyone but members and admins.
func (h *Handler) load(c *gin.Context) (*Lobby, *Member, bool) {
	ctx := c.Request.Context()
	l, err := h.repo.FindByName(ctx, c.Param("name"))
	if err != nil {
		httpx.Abort(c, toHTTP(err))
		return nil, nil, false
	}
	u := user.Current(c)
	var m *Member
	if u != nil {
		if m, err = h.repo.Membership(ctx, l.ID, u.ID); err != nil {
			httpx.Abort(c, err)
			return nil, nil, false
		}
	}
	if l.IsPrivate && m == nil && (u == nil || !u.IsAdmin) {
		httpx.Abort(c, toHTTP(ErrNotFound))
		return nil, nil, false
	}
	return l, m, true
}

// requireManager allows the owner and admins.
func (h *Handler) requireManager(c *gin.Context, l *Lobby) bool {
	if u := user.Current(c); u.ID != l.OwnerID && !u.IsAdmin {
		httpx.Abort(c, httpx.ErrForbidden)
		return false
	}
	return true
}

func (h *Handler) respond(c *gin.Context, status int, l *Lobby) {
	out, err := h.publics(c, []Lobby{*l})
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	c.JSON(status, out[0])
}

func (h *Handler) publics(c *gin.Context, items []Lobby) ([]Public, error) {
	ctx := c.Request.Context()
	viewer := viewerID(c)
	ids := make([]string, len(items))
	for i := range items {
		ids[i] = items[i].ID
	}
	counts, err := h.repo.MemberCounts(ctx, ids)
	if err != nil {
		return nil, err
	}
	member, err := h.repo.Memberships(ctx, ids, viewer)
	if err != nil {
		return nil, err
	}
	unread, err := h.repo.UnreadCounts(ctx, viewer, ids)
	if err != nil {
		return nil, err
	}
	out := make([]Public, len(items))
	for i, l := range items {
		role := RoleNone
		switch {
		case viewer != "" && l.OwnerID == viewer:
			role = RoleOwner
		case member[l.ID]:
			role = RoleMember
		}
		out[i] = Public{
			ID: l.ID, Name: l.Name, IsPrivate: l.IsPrivate, Closed: l.Closed(), ClosedAt: l.ClosedAt,
			Owner: l.Owner.Author(), MemberCount: counts[l.ID], Role: role, Unread: unread[l.ID],
			LastActivityAt: l.LastActivityAt, CreatedAt: l.CreatedAt,
		}
	}
	return out, nil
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
	case errors.Is(err, ErrInvalidName), errors.Is(err, ErrInvalidContent), errors.Is(err, ErrInvalidCursor):
		return httpx.NewError(http.StatusBadRequest, "validation_failed", err.Error())
	case errors.Is(err, ErrNameTaken):
		return httpx.NewError(http.StatusConflict, "name_taken", err.Error())
	case errors.Is(err, ErrLimitReached):
		return httpx.NewError(http.StatusConflict, "lobby_limit", err.Error())
	case errors.Is(err, ErrClosed):
		return httpx.NewError(http.StatusConflict, "lobby_closed", err.Error())
	case errors.Is(err, ErrNotPublic):
		return httpx.NewError(http.StatusForbidden, "lobby_private", err.Error())
	case errors.Is(err, ErrNotPrivate):
		return httpx.NewError(http.StatusConflict, "lobby_public", err.Error())
	case errors.Is(err, ErrNotMember):
		return httpx.NewError(http.StatusForbidden, "not_member", err.Error())
	case errors.Is(err, ErrOwnerLeaving):
		return httpx.NewError(http.StatusConflict, "owner_cannot_leave", err.Error())
	}
	return err
}

package auth

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/shamir0xe/0xespace-core/internal/httpx"
	"github.com/shamir0xe/0xespace-core/internal/user"
)

const tokenIDKey = "auth_token_id" //nolint:gosec // gin context key, not a credential

type Handler struct {
	svc *Service
}

func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// Register mounts the /auth routes; limit is applied to all of them.
func (h *Handler) Register(rg *gin.RouterGroup, limit gin.HandlerFunc) {
	g := rg.Group("/auth", limit)
	g.POST("/register", h.register)
	g.POST("/verify-email", h.verifyEmail)
	g.POST("/resend-code", h.resendCode)
	g.POST("/login", h.login)
	g.POST("/logout", h.RequireAuth(), h.logout)
	g.POST("/password/forgot", h.forgotPassword)
	g.POST("/password/reset", h.resetPassword)
}

type sessionResponse struct {
	Token     string      `json:"token"`
	TokenType string      `json:"token_type"`
	User      user.Public `json:"user"`
}

func newSessionResponse(s *Session) sessionResponse {
	return sessionResponse{Token: s.Token, TokenType: "Bearer", User: s.User.Public()}
}

var acceptedResponse = gin.H{"message": "if the address is registered, an email is on its way"}

func (h *Handler) register(c *gin.Context) {
	var req struct {
		Username string `json:"username" binding:"required"`
		Email    string `json:"email" binding:"required"`
		Password string `json:"password" binding:"required"`
		Name     string `json:"name"`
	}
	if !httpx.BindJSON(c, &req) {
		return
	}
	u, sent, err := h.svc.Register(c.Request.Context(), RegisterInput(req))
	if err != nil {
		httpx.Abort(c, toHTTP(err))
		return
	}
	c.JSON(http.StatusCreated, gin.H{"user": u.Public(), "verification_email_sent": sent})
}

func (h *Handler) verifyEmail(c *gin.Context) {
	var req struct {
		Login string `json:"login" binding:"required"`
		Code  string `json:"code" binding:"required"`
	}
	if !httpx.BindJSON(c, &req) {
		return
	}
	s, err := h.svc.VerifyEmail(c.Request.Context(), req.Login, req.Code)
	if err != nil {
		httpx.Abort(c, toHTTP(err))
		return
	}
	c.JSON(http.StatusOK, newSessionResponse(s))
}

func (h *Handler) resendCode(c *gin.Context) {
	var req struct {
		Email string `json:"email" binding:"required"`
	}
	if !httpx.BindJSON(c, &req) {
		return
	}
	if err := h.svc.ResendVerification(c.Request.Context(), req.Email); err != nil {
		httpx.Abort(c, toHTTP(err))
		return
	}
	c.JSON(http.StatusAccepted, acceptedResponse)
}

func (h *Handler) login(c *gin.Context) {
	var req struct {
		Login    string `json:"login" binding:"required"`
		Password string `json:"password" binding:"required"`
	}
	if !httpx.BindJSON(c, &req) {
		return
	}
	s, err := h.svc.Login(c.Request.Context(), req.Login, req.Password)
	if err != nil {
		httpx.Abort(c, toHTTP(err))
		return
	}
	c.JSON(http.StatusOK, newSessionResponse(s))
}

func (h *Handler) logout(c *gin.Context) {
	if err := h.svc.Logout(c.Request.Context(), c.GetString(tokenIDKey)); err != nil {
		httpx.Abort(c, toHTTP(err))
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *Handler) forgotPassword(c *gin.Context) {
	var req struct {
		Email string `json:"email" binding:"required"`
	}
	if !httpx.BindJSON(c, &req) {
		return
	}
	if err := h.svc.ForgotPassword(c.Request.Context(), req.Email); err != nil {
		httpx.Abort(c, toHTTP(err))
		return
	}
	c.JSON(http.StatusAccepted, acceptedResponse)
}

func (h *Handler) resetPassword(c *gin.Context) {
	var req struct {
		Email    string `json:"email" binding:"required"`
		Code     string `json:"code" binding:"required"`
		Password string `json:"password" binding:"required"`
	}
	if !httpx.BindJSON(c, &req) {
		return
	}
	if err := h.svc.ResetPassword(c.Request.Context(), req.Email, req.Code, req.Password); err != nil {
		httpx.Abort(c, toHTTP(err))
		return
	}
	c.Status(http.StatusNoContent)
}

// RequireAuth authenticates "Authorization: Bearer <token>" and stores the user
// on the context (see user.Current).
// TokenID is the id of the request's login session (a hash of its bearer
// token), or "" when the request wasn't authenticated.
func TokenID(c *gin.Context) string { return c.GetString(tokenIDKey) }

func (h *Handler) RequireAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		scheme, token, ok := strings.Cut(c.GetHeader("Authorization"), " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") || token == "" {
			httpx.Abort(c, httpx.ErrUnauthorized)
			return
		}
		u, t, err := h.svc.Authenticate(c.Request.Context(), strings.TrimSpace(token))
		if err != nil {
			httpx.Abort(c, toHTTP(err))
			return
		}
		user.SetCurrent(c, u)
		c.Set(tokenIDKey, t.ID)
		c.Next()
	}
}

// OptionalAuth identifies the user when an Authorization header is sent and lets
// anonymous requests through. An invalid or expired token is still rejected, so
// clients notice they were logged out.
func (h *Handler) OptionalAuth() gin.HandlerFunc {
	required := h.RequireAuth()
	return func(c *gin.Context) {
		if c.GetHeader("Authorization") == "" {
			c.Next()
			return
		}
		required(c)
	}
}

// RequireAdmin must run after RequireAuth.
func RequireAdmin() gin.HandlerFunc {
	return func(c *gin.Context) {
		if u := user.Current(c); u == nil || !u.IsAdmin {
			httpx.Abort(c, httpx.ErrForbidden)
			return
		}
		c.Next()
	}
}

func toHTTP(err error) error {
	var ve *ValidationError
	switch {
	case errors.As(err, &ve):
		return httpx.NewError(http.StatusBadRequest, "validation_failed", ve.Error())
	case errors.Is(err, ErrInvalidCredentials):
		return httpx.NewError(http.StatusUnauthorized, "invalid_credentials", err.Error())
	case errors.Is(err, ErrUnauthenticated):
		return httpx.NewError(http.StatusUnauthorized, httpx.ErrUnauthorized.Code, err.Error())
	case errors.Is(err, ErrEmailNotVerified):
		return httpx.NewError(http.StatusForbidden, "email_not_verified", err.Error())
	case errors.Is(err, ErrAlreadyVerified):
		return httpx.NewError(http.StatusConflict, "already_verified", err.Error())
	case errors.Is(err, ErrUsernameTaken):
		return httpx.NewError(http.StatusConflict, "username_taken", err.Error())
	case errors.Is(err, ErrEmailTaken):
		return httpx.NewError(http.StatusConflict, "email_taken", err.Error())
	case errors.Is(err, ErrCodeInvalid):
		return httpx.NewError(http.StatusBadRequest, "invalid_code", err.Error())
	case errors.Is(err, ErrCodeExpired):
		return httpx.NewError(http.StatusBadRequest, "code_expired", err.Error()+", request a new one")
	case errors.Is(err, ErrCodeAttemptsExceeded):
		return httpx.NewError(http.StatusTooManyRequests, "too_many_attempts", err.Error()+", request a new one")
	}
	return err
}

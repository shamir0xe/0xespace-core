// Package server wires the gin engine, middlewares and routes.
package server

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/shamir0xe/0xespace-core/internal/ai"
	"github.com/shamir0xe/0xespace-core/internal/ai/openrouter"
	"github.com/shamir0xe/0xespace-core/internal/auth"
	"github.com/shamir0xe/0xespace-core/internal/comment"
	"github.com/shamir0xe/0xespace-core/internal/config"
	"github.com/shamir0xe/0xespace-core/internal/flashcard"
	"github.com/shamir0xe/0xespace-core/internal/httpx"
	"github.com/shamir0xe/0xespace-core/internal/kv"
	"github.com/shamir0xe/0xespace-core/internal/lobby"
	"github.com/shamir0xe/0xespace-core/internal/mail"
	"github.com/shamir0xe/0xespace-core/internal/post"
	"github.com/shamir0xe/0xespace-core/internal/ratelimit"
	"github.com/shamir0xe/0xespace-core/internal/server/middleware"
	"github.com/shamir0xe/0xespace-core/internal/user"
)

type Deps struct {
	Config config.Config
	Log    *slog.Logger
	DB     *gorm.DB
	Mailer mail.Mailer
	// Done is closed when the server shuts down; it ends the open event streams.
	Done <-chan struct{}
	// AI answers the "ai" command; nil builds it from Config.AI (tests pass a fake).
	AI ai.Provider
}

// newAIProvider returns the configured provider, or nil without an API key.
func newAIProvider(c config.AI) ai.Provider {
	if c.OpenRouterAPIKey == "" {
		return nil
	}
	return openrouter.New(c.OpenRouterAPIKey, c.OpenRouterBaseURL, c.Timeout)
}

// maxBodyBytes caps request bodies; the largest legitimate one is a 256 KB post.
const maxBodyBytes = 1 << 20

func NewRouter(d Deps) (*gin.Engine, error) {
	if d.Config.IsProduction() {
		gin.SetMode(gin.ReleaseMode)
	}
	r := gin.New()
	if err := r.SetTrustedProxies(d.Config.HTTP.TrustedProxies); err != nil {
		return nil, err
	}

	r.Use(
		middleware.RequestID(),
		middleware.Logger(d.Log),
		middleware.Recovery(d.Log),
		middleware.MaxBodyBytes(maxBodyBytes),
	)
	if origins := d.Config.HTTP.CORSAllowedOrigins; len(origins) > 0 {
		r.Use(cors.New(cors.Config{
			AllowOrigins:  origins,
			AllowMethods:  []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete},
			AllowHeaders:  []string{"Authorization", "Content-Type", middleware.RequestIDHeader},
			ExposeHeaders: []string{middleware.RequestIDHeader},
			MaxAge:        12 * time.Hour,
		}))
	}

	r.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	r.GET("/readyz", readiness(d.DB))
	r.NoRoute(func(c *gin.Context) { httpx.Abort(c, httpx.ErrNotFound) })

	authSvc, err := auth.NewService(d.DB, d.Mailer, d.Config.Auth, d.Log)
	if err != nil {
		return nil, err
	}
	authHandler := auth.NewHandler(authSvc)
	authLimit := ratelimit.PerMinute(d.Config.Auth.RateLimitPerMinute).Middleware()

	requireAuth := authHandler.RequireAuth()
	optionalAuth := authHandler.OptionalAuth()
	requireAdmin := auth.RequireAdmin()
	commentLimit := ratelimit.PerMinute(d.Config.Blog.CommentRateLimitPerMinute).
		MiddlewareBy(func(c *gin.Context) string { return user.Current(c).ID })

	v1 := r.Group("/api/v1")
	authHandler.Register(v1, authLimit)
	user.NewHandler().Register(v1, requireAuth)

	posts := post.NewHandler(d.DB)
	posts.Register(v1, post.Middlewares{Auth: requireAuth, OptionalAuth: optionalAuth, Admin: requireAdmin})
	comment.NewHandler(d.DB, posts.Exists()).Register(v1, comment.Middlewares{
		Auth: requireAuth, OptionalAuth: optionalAuth, CreateLimit: commentLimit,
	})
	kv.NewHandler(d.DB).Register(v1, kv.Middlewares{Auth: requireAuth, OptionalAuth: optionalAuth, Admin: requireAdmin})

	hub := lobby.NewHub()
	if d.Done != nil {
		go func() {
			<-d.Done
			hub.Close()
		}()
	}
	messageLimit := ratelimit.PerMinute(d.Config.Lobby.MessageRateLimitPerMinute).
		MiddlewareBy(func(c *gin.Context) string { return user.Current(c).ID })
	lobby.NewHandler(d.DB, hub).Register(v1, lobby.Middlewares{
		Auth: requireAuth, OptionalAuth: optionalAuth, MessageLimit: messageLimit,
	})

	provider := d.AI
	if provider == nil {
		provider = newAIProvider(d.Config.AI)
	}
	aiLimit := ratelimit.PerMinute(d.Config.AI.RateLimitPerMinute).
		MiddlewareBy(func(c *gin.Context) string { return user.Current(c).ID })
	aiOpts := ai.Options{
		Model:             d.Config.AI.Model,
		MaxTokens:         d.Config.AI.MaxTokens,
		HistoryMessages:   d.Config.AI.HistoryMessages,
		MaxCostPerUserUSD: d.Config.AI.MaxCostPerUserUSD,
		Timeout:           d.Config.AI.Timeout,
	}
	aiSvc := ai.NewService(d.DB, provider, aiOpts)
	ai.NewHandler(d.DB, aiSvc, auth.TokenID, aiOpts).Register(v1, ai.Middlewares{Auth: requireAuth, ChatLimit: aiLimit})
	flashcard.NewHandler(d.DB, aiSvc, auth.TokenID, d.Config.Cards.NewPerDay).
		Register(v1, flashcard.Middlewares{Auth: requireAuth, AILimit: aiLimit})

	return r, nil
}

func readiness(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		sqlDB, err := db.DB()
		if err == nil {
			err = sqlDB.PingContext(ctx)
		}
		if err != nil {
			_ = c.Error(err)
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "unavailable", "database": "down"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok", "database": "up"})
	}
}

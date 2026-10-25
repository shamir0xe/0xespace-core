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

	"github.com/shamir0xe/0xe-space-api/internal/auth"
	"github.com/shamir0xe/0xe-space-api/internal/config"
	"github.com/shamir0xe/0xe-space-api/internal/httpx"
	"github.com/shamir0xe/0xe-space-api/internal/mail"
	"github.com/shamir0xe/0xe-space-api/internal/ratelimit"
	"github.com/shamir0xe/0xe-space-api/internal/server/middleware"
	"github.com/shamir0xe/0xe-space-api/internal/user"
)

type Deps struct {
	Config config.Config
	Log    *slog.Logger
	DB     *gorm.DB
	Mailer mail.Mailer
}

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

	v1 := r.Group("/api/v1")
	authHandler.Register(v1, authLimit)
	user.NewHandler().Register(v1, authHandler.RequireAuth())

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

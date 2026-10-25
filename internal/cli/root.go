// Package cli defines the cobra command tree of the api binary.
package cli

import (
	"log/slog"

	"github.com/spf13/cobra"
	"gorm.io/gorm"

	"github.com/shamir0xe/0xe-space-api/internal/config"
	"github.com/shamir0xe/0xe-space-api/internal/platform/database"
	"github.com/shamir0xe/0xe-space-api/internal/platform/logger"
)

// app carries state shared by all commands. Config is loaded lazily so that
// commands which don't need it (e.g. `migrate create`) work without env vars.
type app struct {
	version string
	cfg     *config.Config
	log     *slog.Logger
}

func (a *app) config() (config.Config, error) {
	if a.cfg == nil {
		cfg, err := config.Load()
		if err != nil {
			return config.Config{}, err
		}
		a.cfg = &cfg
		a.log = logger.New(cfg.Log.Level, cfg.Log.Format).With(slog.String("version", a.version))
	}
	return *a.cfg, nil
}

func NewRootCmd(version string) *cobra.Command {
	a := &app{version: version}

	root := &cobra.Command{
		Use:           "api",
		Short:         "0xespace backend API",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
		// Running `api` without a subcommand starts the server.
		RunE: func(cmd *cobra.Command, args []string) error {
			return runServe(cmd.Context(), a)
		},
	}
	root.AddCommand(
		newServeCmd(a),
		newMigrateCmd(a),
		newMailCmd(a),
	)
	return root
}

func closeDB(db *gorm.DB, log *slog.Logger) {
	if err := database.Close(db); err != nil {
		log.Error("close database", slog.Any("error", err))
	}
}

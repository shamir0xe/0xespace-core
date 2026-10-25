package cli

import (
	"github.com/spf13/cobra"

	"github.com/shamir0xe/0xespace-core/internal/platform/database"
	"github.com/shamir0xe/0xespace-core/migrations"
)

func newMigrateCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "migrate",
		Short: "Manage database migrations (embedded goose SQL files)",
	}

	// goose commands that run against the database.
	for _, c := range []struct {
		use, short string
		args       cobra.PositionalArgs
	}{
		{"up", "Apply all pending migrations", cobra.NoArgs},
		{"up-to VERSION", "Apply migrations up to VERSION", cobra.ExactArgs(1)},
		{"down", "Roll back the latest migration", cobra.NoArgs},
		{"down-to VERSION", "Roll back migrations down to VERSION", cobra.ExactArgs(1)},
		{"status", "Show the status of every migration", cobra.NoArgs},
		{"version", "Print the current database version", cobra.NoArgs},
	} {
		cmd.AddCommand(&cobra.Command{
			Use:   c.use,
			Short: c.short,
			Args:  c.args,
			RunE: func(cmd *cobra.Command, args []string) error {
				return runMigration(cmd, a, args)
			},
		})
	}

	var dir string
	create := &cobra.Command{
		Use:   "create NAME",
		Short: "Create a new SQL migration file",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return migrations.Create(dir, args[0])
		},
	}
	create.Flags().StringVar(&dir, "dir", "migrations", "directory to write the migration into")
	cmd.AddCommand(create)

	return cmd
}

func runMigration(cmd *cobra.Command, a *app, args []string) error {
	cfg, err := a.config()
	if err != nil {
		return err
	}
	db, err := database.Open(cmd.Context(), cfg.DB, a.log)
	if err != nil {
		return err
	}
	defer closeDB(db, a.log)

	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	return migrations.Run(cmd.Context(), sqlDB, cmd.Name(), args...)
}

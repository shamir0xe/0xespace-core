package cli

import (
	"log/slog"

	"github.com/spf13/cobra"

	"github.com/shamir0xe/0xe-space-api/internal/mail"
)

func newMailCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mail",
		Short: "Email utilities",
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "test TO",
		Short: "Send the verification template to an address via the configured mailer",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := a.config()
			if err != nil {
				return err
			}
			mailer, err := mail.New(cfg.Mail, a.log)
			if err != nil {
				return err
			}
			msg, err := mail.VerificationEmail(args[0], mail.VerificationData{
				Username: "test-user",
				Code:     "12345",
				UserID:   "test",
			})
			if err != nil {
				return err
			}
			if err := mailer.Send(cmd.Context(), msg); err != nil {
				return err
			}
			a.log.Info("test mail sent", slog.String("to", args[0]), slog.String("driver", cfg.Mail.Driver))
			return nil
		},
	})
	return cmd
}

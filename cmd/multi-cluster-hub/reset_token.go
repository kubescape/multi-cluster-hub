package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/kubescape/multi-cluster-hub/internal/config"
	"github.com/kubescape/multi-cluster-hub/internal/server"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
)

// maxTokenInput bounds what reset-token reads, far above the longest valid token.
const maxTokenInput = 4 << 10

// resetToken sets a new hub token for an operator who lost it. It runs beside
// the hub on the same database, from `kubectl exec` in an image without a shell,
// and reads the token from stdin so that it stays out of the command line.
func resetToken(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	flags := flag.NewFlagSet("reset-token", flag.ContinueOnError)
	configPath := flags.String("config", config.DefaultPath, "path to the configuration file")
	secretConfigPath := flags.String("secret-config", config.DefaultSecretPath, "path to the secret configuration file")
	mustChange := flags.Bool("must-change", false, "the token must be changed at its next use")
	flags.SetOutput(stdout)
	flags.Usage = func() {
		fmt.Fprintln(stdout, "Usage: multi-cluster-hub reset-token [flags] < file-with-the-new-token")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return errors.New("the token is read from stdin, not from the arguments")
	}

	input, err := io.ReadAll(io.LimitReader(stdin, maxTokenInput))
	if err != nil {
		return fmt.Errorf("read the token from stdin: %w", err)
	}
	token := strings.TrimSpace(string(input))
	if err := server.CheckHubToken(token); err != nil {
		return fmt.Errorf("the token on stdin: %w", err)
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}
	secrets, err := config.LoadSecrets(*secretConfigPath)
	if err != nil {
		return fmt.Errorf("load secret configuration: %w", err)
	}
	db, err := openDatabase(ctx, cfg, secrets)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer db.Close()
	// A database the hub never started on has no settings table yet.
	if err := sqlstore.Migrate(ctx, db); err != nil {
		return fmt.Errorf("migrate database: %w", err)
	}
	if err := sqlstore.NewHubToken(db).Reset(ctx, token, *mustChange); err != nil {
		return fmt.Errorf("store the token: %w", err)
	}
	fmt.Fprintln(stdout, "The hub token is reset. The old token no longer works.")
	return nil
}

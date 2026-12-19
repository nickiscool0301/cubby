// Command cubby: `serve`, `migrate`, and `user add|passwd|list`.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"
	"golang.org/x/term"

	"cubby/internal/blob"
	"cubby/internal/config"
	"cubby/internal/db"
	"cubby/internal/httpapi"
	"cubby/internal/logging"
)

const usage = `usage:
  cubby [--config path] serve
  cubby [--config path] migrate
  cubby [--config path] user add <name> [--admin]
  cubby [--config path] user passwd <name>
  cubby [--config path] user list

Password for user add/passwd is prompted, or read from CUBBY_PASSWORD.`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// parseArgs lets flags appear anywhere ("user add nick --admin"), which the
// stdlib flag package doesn't do on its own. Returns positional args.
func parseArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return pos, nil
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("cubby", flag.ContinueOnError)
	cfgPath := fs.String("config", "/etc/cubby/config.yaml", "path to config.yaml")
	admin := fs.Bool("admin", false, "make the new user an admin (user add)")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		return errors.New(usage)
	}
	explicit := false
	fs.Visit(func(f *flag.Flag) { explicit = explicit || f.Name == "config" })

	cfg, err := config.Load(*cfgPath, explicit)
	if err != nil {
		return err
	}
	log, err := logging.New(cfg.Log.Level, cfg.Log.Format)
	if err != nil {
		return err
	}
	defer log.Sync()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch pos[0] {
	case "serve":
		return serve(ctx, cfg, log)
	case "migrate":
		pool, err := db.NewPool(ctx, cfg.DatabaseURL(), cfg.Database.MaxConns)
		if err != nil {
			return err
		}
		defer pool.Close()
		if err := db.Migrate(ctx, pool); err != nil {
			return err
		}
		log.Info("migrations applied")
		return nil
	case "user":
		pool, err := db.NewPool(ctx, cfg.DatabaseURL(), cfg.Database.MaxConns)
		if err != nil {
			return err
		}
		defer pool.Close()
		return userCmd(ctx, cfg, pool, log, pos[1:], *admin)
	}
	return errors.New(usage)
}

func serve(ctx context.Context, cfg *config.Config, log *zap.Logger) error {
	store, err := blob.NewDisk(cfg.Blob.Root)
	if err != nil {
		return fmt.Errorf("blob store: %w", err)
	}
	if err := store.CheckMarker(); err != nil {
		return fmt.Errorf("%w: expected %s/.cubby-volume (is the drive mounted?)", err, cfg.Blob.Root)
	}
	pool, err := db.NewPool(ctx, cfg.DatabaseURL(), cfg.Database.MaxConns)
	if err != nil {
		return err
	}
	defer pool.Close()

	app, err := httpapi.NewApp(cfg, pool, store, log)
	if err != nil {
		return err
	}
	// Background cleanup loops stop when ctx is cancelled (SIGINT/SIGTERM).
	go app.Upload.RunCleanup(ctx)
	go app.Auth.RunCleanup(ctx)

	// No Read/WriteTimeout: they would cut off multi-GB uploads and video streams.
	srv := &http.Server{Addr: cfg.Server.Listen, Handler: app.Handler, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()
	log.Info("listening", zap.String("addr", cfg.Server.Listen))

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	shutCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return srv.Shutdown(shutCtx)
}

func userCmd(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool, log *zap.Logger, args []string, admin bool) error {
	// The auth service is all we need; the limiter and cookie settings are unused here.
	svc, err := newAuth(cfg, pool, log)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "list":
		users, err := svc.ListUsers(ctx)
		if err != nil {
			return err
		}
		for _, u := range users {
			role := "user"
			if u.IsAdmin {
				role = "admin"
			}
			fmt.Printf("%-20s %-6s %s\n", u.Username, role, u.CreatedAt.Format(time.RFC3339))
		}
		return nil
	case "add", "passwd":
		if len(args) != 2 {
			return errors.New(usage)
		}
		pw, err := readPassword()
		if err != nil {
			return err
		}
		if args[0] == "add" {
			if _, err := svc.CreateUser(ctx, args[1], pw, admin); err != nil {
				return err
			}
			fmt.Printf("user %q created\n", args[1])
			return nil
		}
		if err := svc.SetPassword(ctx, args[1], pw); err != nil {
			return err
		}
		fmt.Printf("password updated for %q (all sessions signed out)\n", args[1])
		return nil
	}
	return errors.New(usage)
}

// readPassword uses CUBBY_PASSWORD when set (scripts), else prompts twice on the terminal.
func readPassword() (string, error) {
	if pw := os.Getenv("CUBBY_PASSWORD"); pw != "" {
		return pw, nil
	}
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", errors.New("no terminal: set CUBBY_PASSWORD to provide the password")
	}
	fmt.Fprint(os.Stderr, "Password: ")
	a, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	fmt.Fprint(os.Stderr, "Repeat password: ")
	b, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	if string(a) != string(b) {
		return "", errors.New("passwords do not match")
	}
	return string(a), nil
}

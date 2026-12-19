// Package config loads config.yaml with CUBBY_* environment overrides (Viper).
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/spf13/viper"
)

type Config struct {
	Server struct {
		Listen       string `mapstructure:"listen"`
		PublicOrigin string `mapstructure:"public_origin"`
	} `mapstructure:"server"`
	Log struct {
		Level  string `mapstructure:"level"`
		Format string `mapstructure:"format"`
	} `mapstructure:"log"`
	Database struct {
		Host     string `mapstructure:"host"`
		Port     int    `mapstructure:"port"`
		Name     string `mapstructure:"name"`
		User     string `mapstructure:"user"`
		Password string `mapstructure:"password"` // env only: CUBBY_DATABASE_PASSWORD
		MaxConns int32  `mapstructure:"max_conns"`
	} `mapstructure:"database"`
	Blob struct {
		Root         string `mapstructure:"root"`
		MinFreeBytes uint64 `mapstructure:"min_free_bytes"`
	} `mapstructure:"blob"`
	Upload struct {
		PartSize     int           `mapstructure:"part_size"`
		MaxFileSize  int64         `mapstructure:"max_file_size"`
		AbandonAfter time.Duration `mapstructure:"abandon_after"`
	} `mapstructure:"upload"`
	Session struct {
		TTL time.Duration `mapstructure:"ttl"`
	} `mapstructure:"session"`
	Auth struct {
		LoginRatePerMinute int `mapstructure:"login_rate_per_minute"`
	} `mapstructure:"auth"`
}

// Load reads the YAML file at path (if it exists) and applies env overrides.
// A missing file is an error only when mustExist is true (the user passed --config).
func Load(path string, mustExist bool) (*Config, error) {
	v := viper.New()
	v.SetEnvPrefix("CUBBY")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	// Viper only consults env vars for keys it knows about, so every key
	// (including the env-only password) needs a default.
	defaults := map[string]any{
		"server.listen":              ":8081",
		"server.public_origin":       "",
		"log.level":                  "info",
		"log.format":                 "json",
		"database.host":              "localhost",
		"database.port":              5432,
		"database.name":              "cubby",
		"database.user":              "cubby",
		"database.password":          "",
		"database.max_conns":         10,
		"blob.root":                  "/data",
		"blob.min_free_bytes":        5368709120,
		"upload.part_size":           8388608,
		"upload.max_file_size":       5368709120,
		"upload.abandon_after":       "24h",
		"session.ttl":                "720h",
		"auth.login_rate_per_minute": 5,
	}
	for k, val := range defaults {
		v.SetDefault(k, val)
	}

	v.SetConfigFile(path)
	if err := v.ReadInConfig(); err != nil {
		if !errors.Is(err, os.ErrNotExist) || mustExist {
			return nil, fmt.Errorf("read config %s: %w", path, err)
		}
	}

	var c Config
	if err := v.Unmarshal(&c); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	return &c, nil
}

func (c *Config) Validate() error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }

	if u, err := url.Parse(c.Server.PublicOrigin); err != nil || u.Scheme == "" || u.Host == "" || u.Path != "" && u.Path != "/" {
		bad("server.public_origin must be an origin like https://host (got %q)", c.Server.PublicOrigin)
	}
	c.Server.PublicOrigin = strings.TrimSuffix(c.Server.PublicOrigin, "/")
	if c.Server.Listen == "" {
		bad("server.listen is required")
	}
	switch c.Log.Level {
	case "debug", "info", "warn", "error":
	default:
		bad("log.level must be debug|info|warn|error (got %q)", c.Log.Level)
	}
	if c.Log.Format != "json" && c.Log.Format != "console" {
		bad("log.format must be json|console (got %q)", c.Log.Format)
	}
	if c.Database.Password == "" {
		bad("database.password is required: set CUBBY_DATABASE_PASSWORD")
	}
	if c.Database.Host == "" || c.Database.Name == "" || c.Database.User == "" {
		bad("database.host, name and user are required")
	}
	if c.Database.MaxConns < 1 {
		bad("database.max_conns must be >= 1")
	}
	if c.Blob.Root == "" {
		bad("blob.root is required")
	}
	if c.Upload.PartSize < 1<<20 {
		bad("upload.part_size must be >= 1 MiB")
	}
	if c.Upload.MaxFileSize < 1 {
		bad("upload.max_file_size must be > 0")
	}
	if c.Upload.AbandonAfter <= 0 || c.Session.TTL <= 0 {
		bad("upload.abandon_after and session.ttl must be positive durations")
	}
	if c.Auth.LoginRatePerMinute < 1 {
		bad("auth.login_rate_per_minute must be >= 1")
	}
	return errors.Join(errs...)
}

// DatabaseURL builds the pgx connection string (password escaped by net/url).
func (c *Config) DatabaseURL() string {
	u := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(c.Database.User, c.Database.Password),
		Host:   fmt.Sprintf("%s:%d", c.Database.Host, c.Database.Port),
		Path:   c.Database.Name,
	}
	q := u.Query()
	q.Set("sslmode", "disable") // postgres is only reachable on the compose network
	u.RawQuery = q.Encode()
	return u.String()
}

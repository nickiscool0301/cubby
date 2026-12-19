package main

import (
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"cubby/internal/auth"
	"cubby/internal/config"
)

func newAuth(cfg *config.Config, pool *pgxpool.Pool, log *zap.Logger) (*auth.Service, error) {
	return auth.New(pool, cfg.Session.TTL, true, cfg.Auth.LoginRatePerMinute, log)
}

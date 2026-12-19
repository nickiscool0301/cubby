package httpapi

import (
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"cubby/internal/auth"
	"cubby/internal/blob"
	"cubby/internal/config"
	"cubby/internal/nodes"
	"cubby/internal/thumb"
	"cubby/internal/upload"
)

// App is the fully wired server: the HTTP handler plus the services whose
// background cleanup loops `cubby serve` must start.
type App struct {
	Handler http.Handler
	Upload  *upload.Service
	Auth    *auth.Service
}

// NewApp builds every service from config and wires them into the router.
func NewApp(cfg *config.Config, pool *pgxpool.Pool, store blob.Store, log *zap.Logger) (*App, error) {
	authSvc, err := auth.New(pool, cfg.Session.TTL, strings.HasPrefix(cfg.Server.PublicOrigin, "https://"),
		cfg.Auth.LoginRatePerMinute, log)
	if err != nil {
		return nil, err
	}
	nodeSvc := nodes.NewService(pool, store, log)
	uploadSvc := upload.NewService(nodes.NewUploadRepo(pool, nodeSvc), store, upload.Config{
		PartSize: cfg.Upload.PartSize, MaxFileSize: cfg.Upload.MaxFileSize,
		MinFreeBytes: cfg.Blob.MinFreeBytes, AbandonAfter: cfg.Upload.AbandonAfter,
	}, log)
	return &App{
		Upload: uploadSvc,
		Auth:   authSvc,
		Handler: New(Deps{
			Log: log, PublicOrigin: cfg.Server.PublicOrigin, Pool: pool, Auth: authSvc, Nodes: nodeSvc,
			Store: store, Thumbs: thumb.New(store, log),
			Upload: upload.NewHandler(uploadSvc, auth.UserID, log),
		}),
	}, nil
}

// Package auth: passwords, DB-backed sessions, middleware, CSRF, login limits.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"cubby/internal/db"
)

const CookieName = "cubby_session"

var (
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrUserExists         = errors.New("user already exists")
)

type Service struct {
	pool    *pgxpool.Pool
	q       *db.Queries
	ttl     time.Duration
	secure  bool
	log     *zap.Logger
	dummy   string // hash verified when the user doesn't exist, to equalise timing
	Limiter *LoginLimiter
}

// New builds the auth service. secureCookie should be true whenever the
// public origin is https (it always is in production).
func New(pool *pgxpool.Pool, ttl time.Duration, secureCookie bool, loginPerMinute int, log *zap.Logger) (*Service, error) {
	dummy, err := HashPassword("cubby-dummy-password")
	if err != nil {
		return nil, err
	}
	return &Service{
		pool: pool, q: db.New(pool), ttl: ttl, secure: secureCookie, log: log,
		dummy: dummy, Limiter: NewLoginLimiter(loginPerMinute),
	}, nil
}

func hashToken(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// Login verifies credentials and starts a session. The error is the same
// whether the user is missing or the password is wrong.
func (s *Service) Login(ctx context.Context, username, password string) (db.User, string, error) {
	u, err := s.q.GetUserByUsername(ctx, username)
	hash := u.PasswordHash
	if errors.Is(err, pgx.ErrNoRows) {
		hash = s.dummy
	} else if err != nil {
		return db.User{}, "", err
	}
	ok, verr := VerifyPassword(password, hash)
	if verr != nil || !ok || errors.Is(err, pgx.ErrNoRows) {
		return db.User{}, "", ErrInvalidCredentials
	}

	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return db.User{}, "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	if err := s.q.CreateSession(ctx, db.CreateSessionParams{
		TokenHash: hashToken(token), UserID: u.ID, ExpiresAt: time.Now().Add(s.ttl),
	}); err != nil {
		return db.User{}, "", err
	}
	return u, token, nil
}

func (s *Service) Logout(ctx context.Context, token string) error {
	return s.q.DeleteSession(ctx, hashToken(token))
}

func (s *Service) Cookie(token string) *http.Cookie {
	return &http.Cookie{
		Name: CookieName, Value: token, Path: "/", HttpOnly: true, Secure: s.secure,
		SameSite: http.SameSiteLaxMode, MaxAge: int(s.ttl.Seconds()),
	}
}

func (s *Service) ClearCookie() *http.Cookie {
	c := s.Cookie("")
	c.MaxAge = -1
	return c
}

// userFromToken resolves a cookie token to a user ID, sliding the expiry.
func (s *Service) userFromToken(ctx context.Context, token string) (uuid.UUID, bool) {
	h := hashToken(token)
	sess, err := s.q.GetSession(ctx, h)
	if err != nil {
		return uuid.Nil, false
	}
	// Write at most once per minute rather than on every request.
	if time.Since(sess.LastSeenAt) > time.Minute {
		if err := s.q.TouchSession(ctx, db.TouchSessionParams{TokenHash: h, ExpiresAt: time.Now().Add(s.ttl)}); err != nil {
			s.log.Warn("touch session", zap.Error(err))
		}
	}
	return sess.UserID, true
}

func (s *Service) GetUser(ctx context.Context, id uuid.UUID) (db.User, error) {
	return s.q.GetUserByID(ctx, id)
}

// CreateUser creates the user, their personal space + root folder, and adds
// them to Shared, all in one transaction.
func (s *Service) CreateUser(ctx context.Context, username, password string, isAdmin bool) (db.User, error) {
	username = strings.TrimSpace(username)
	if username == "" || len(password) < 8 {
		return db.User{}, errors.New("username required and password must be at least 8 characters")
	}
	hash, err := HashPassword(password)
	if err != nil {
		return db.User{}, err
	}
	var user db.User
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if _, err := q.GetUserByUsername(ctx, username); err == nil {
			return ErrUserExists
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		user, err = q.CreateUser(ctx, db.CreateUserParams{
			ID: uuid.Must(uuid.NewV7()), Username: username, PasswordHash: hash, IsAdmin: isAdmin,
		})
		if err != nil {
			return err
		}
		spaceID, rootID := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
		// spaces.root_id FK is deferred, so the space can be inserted before its root.
		if err := q.CreateSpace(ctx, db.CreateSpaceParams{ID: spaceID, Kind: "personal", Name: username, RootID: rootID}); err != nil {
			return err
		}
		if _, err := q.InsertNode(ctx, db.InsertNodeParams{
			ID: rootID, SpaceID: spaceID, Kind: "folder", Name: username, CreatedBy: &user.ID,
		}); err != nil {
			return err
		}
		if err := q.AddSpaceMember(ctx, db.AddSpaceMemberParams{SpaceID: spaceID, UserID: user.ID}); err != nil {
			return err
		}
		shared, err := q.GetSharedSpace(ctx)
		if err != nil {
			return err
		}
		return q.AddSpaceMember(ctx, db.AddSpaceMemberParams{SpaceID: shared.ID, UserID: user.ID})
	})
	return user, err
}

// SetPassword changes a password and signs the user out everywhere.
func (s *Service) SetPassword(ctx context.Context, username, password string) error {
	if len(password) < 8 {
		return errors.New("password must be at least 8 characters")
	}
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		u, err := q.GetUserByUsername(ctx, username)
		if err != nil {
			return err
		}
		if _, err := q.UpdatePasswordHash(ctx, db.UpdatePasswordHashParams{ID: u.ID, PasswordHash: hash}); err != nil {
			return err
		}
		return q.DeleteUserSessions(ctx, u.ID)
	})
}

func (s *Service) ListUsers(ctx context.Context) ([]db.User, error) { return s.q.ListUsers(ctx) }

// RunCleanup deletes expired sessions hourly until ctx is cancelled.
func (s *Service) RunCleanup(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if n, err := s.q.DeleteExpiredSessions(ctx); err != nil {
				s.log.Warn("session cleanup", zap.Error(err))
			} else if n > 0 {
				s.log.Info("expired sessions deleted", zap.Int64("count", n))
			}
		}
	}
}

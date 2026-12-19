// Package integration tests the real router against a real Postgres
// (testcontainers) and a temp-dir blob store.
package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"go.uber.org/zap"

	"cubby/internal/auth"
	"cubby/internal/blob"
	"cubby/internal/config"
	"cubby/internal/db"
	"cubby/internal/httpapi"
)

const origin = "https://cubby.test"

var (
	pgContainer *postgres.PostgresContainer
	adminURL    string // connection string to the container's default database
	dbCounter   atomic.Int64
)

func TestMain(m *testing.M) {
	ctx := context.Background()
	c, err := postgres.Run(ctx, "postgres:18-alpine",
		postgres.WithDatabase("postgres"), postgres.WithUsername("cubby"), postgres.WithPassword("secret"),
		postgres.BasicWaitStrategies())
	if err != nil {
		fmt.Fprintln(os.Stderr, "start postgres container (is Docker running?):", err)
		os.Exit(1)
	}
	pgContainer = c
	adminURL, err = c.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	_ = testcontainers.TerminateContainer(c)
	os.Exit(code)
}

type env struct {
	t     *testing.T
	srv   *httptest.Server
	pool  *pgxpool.Pool
	q     *db.Queries
	store *blob.Disk
	root  string
}

// newEnv gives each test its own fresh database (migrated) and blob dir.
func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, adminURL)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	name := fmt.Sprintf("t%d", dbCounter.Add(1))
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(adminURL)
	u.Path = "/" + name
	pool, err := db.NewPool(ctx, u.String(), 10)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".cubby-volume"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := blob.NewDisk(root)
	if err != nil {
		t.Fatal(err)
	}

	var cfg config.Config
	cfg.Server.PublicOrigin = origin
	cfg.Session.TTL = 720 * 3600e9
	cfg.Auth.LoginRatePerMinute = 5
	cfg.Upload.PartSize = 1 << 20
	cfg.Upload.MaxFileSize = 5 << 30
	cfg.Upload.AbandonAfter = 24 * 3600e9
	app, err := httpapi.NewApp(&cfg, pool, store, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(app.Handler)
	t.Cleanup(srv.Close)
	return &env{t: t, srv: srv, pool: pool, q: db.New(pool), store: store, root: root}
}

// client is a tiny API client that keeps the session cookie by hand
// (the cookie is Secure, and httptest serves plain http).
type client struct {
	e      *env
	cookie *http.Cookie
	id     uuid.UUID
	spaces []space
}

type space struct {
	ID     uuid.UUID `json:"id"`
	Kind   string    `json:"kind"`
	Name   string    `json:"name"`
	RootID uuid.UUID `json:"root_id"`
}

func (c *client) personalRoot() uuid.UUID { return c.spaces[0].RootID }
func (c *client) sharedRoot() uuid.UUID {
	for _, s := range c.spaces {
		if s.Kind == "shared" {
			return s.RootID
		}
	}
	panic("no shared space")
}

type resp struct {
	*http.Response
	Body []byte
}

func (r resp) JSON(v any) {
	if err := json.Unmarshal(r.Body, v); err != nil {
		panic(fmt.Sprintf("bad json %q: %v", r.Body, err))
	}
}

func (r resp) Code() string {
	var b struct{ Code string }
	_ = json.Unmarshal(r.Body, &b)
	return b.Code
}

// raw sends a request with full control over headers.
func (c *client) raw(method, path string, body io.Reader, hdr map[string]string) resp {
	c.e.t.Helper()
	req, _ := http.NewRequest(method, c.e.srv.URL+path, body)
	if c.cookie != nil {
		req.AddCookie(c.cookie)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.e.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return resp{res, b}
}

// do sends a JSON request with the CSRF header and Origin a browser would send.
func (c *client) do(method, path string, v any) resp {
	c.e.t.Helper()
	var body io.Reader
	if v != nil {
		b, _ := json.Marshal(v)
		body = bytes.NewReader(b)
	}
	return c.raw(method, path, body, map[string]string{
		"X-Cubby-CSRF": "1", "Origin": origin, "Content-Type": "application/json",
	})
}

func (c *client) mustStatus(r resp, want int) resp {
	c.e.t.Helper()
	if r.StatusCode != want {
		c.e.t.Fatalf("status = %d, want %d; body %s", r.StatusCode, want, r.Body)
	}
	return r
}

// signup creates a user through the same code path as `cubby user add` and logs in.
func (e *env) signup(name string, admin bool) *client {
	e.t.Helper()
	svc, err := auth.New(e.pool, 720*3600e9, true, 5, zap.NewNop())
	if err != nil {
		e.t.Fatal(err)
	}
	u, err := svc.CreateUser(context.Background(), name, "password-"+name, admin)
	if err != nil {
		e.t.Fatal(err)
	}
	c := &client{e: e, id: u.ID}
	c.mustStatus(c.login(name, "password-"+name), 200)
	var me struct{ Spaces []space }
	c.mustStatus(c.do("GET", "/api/me", nil), 200).JSON(&me)
	c.spaces = me.Spaces
	return c
}

func (c *client) login(username, password string) resp {
	r := c.do("POST", "/api/auth/login", map[string]string{"username": username, "password": password})
	for _, ck := range r.Cookies() {
		if ck.Name == "cubby_session" && ck.MaxAge >= 0 {
			c.cookie = ck
		}
	}
	return r
}

type node struct {
	ID       uuid.UUID  `json:"id"`
	SpaceID  uuid.UUID  `json:"space_id"`
	ParentID *uuid.UUID `json:"parent_id"`
	Kind     string     `json:"kind"`
	Name     string     `json:"name"`
	Size     *int64     `json:"size"`
}

func (c *client) mkdir(parent uuid.UUID, name string) node {
	c.e.t.Helper()
	r := c.mustStatus(c.do("POST", "/api/folders", map[string]any{"parent_id": parent, "name": name}), 201)
	var n node
	r.JSON(&n)
	return n
}

func (c *client) children(id uuid.UUID) []node {
	c.e.t.Helper()
	r := c.mustStatus(c.do("GET", "/api/nodes/"+id.String()+"/children", nil), 200)
	var b struct{ Items []node }
	r.JSON(&b)
	return b.Items
}

func names(ns []node) string {
	var s []string
	for _, n := range ns {
		s = append(s, n.Name)
	}
	return strings.Join(s, ",")
}

// addFile inserts a file node plus its blob directly (uploads are tested separately).
func (e *env) addFile(owner *client, parent uuid.UUID, name, content string) (node, string) {
	n, key := e.insertFile(owner, parent, name, content, "text/plain")
	return n, key
}

func (e *env) addFileMime(owner *client, parent uuid.UUID, name, content, mime string) node {
	n, _ := e.insertFile(owner, parent, name, content, mime)
	return n
}

func (e *env) insertFile(owner *client, parent uuid.UUID, name, content, mime string) (node, string) {
	e.t.Helper()
	ctx := context.Background()
	key := blob.NewKey()
	if err := e.store.Put(ctx, key, strings.NewReader(content)); err != nil {
		e.t.Fatal(err)
	}
	p, err := e.q.GetNodeForUser(ctx, db.GetNodeForUserParams{UserID: owner.id, ID: parent})
	if err != nil {
		e.t.Fatal(err)
	}
	size := int64(len(content))
	n, err := e.q.InsertNode(ctx, db.InsertNodeParams{
		ID: uuid.Must(uuid.NewV7()), SpaceID: p.SpaceID, ParentID: &parent, Kind: "file", Name: name,
		BlobKey: &key, Size: &size, MimeType: &mime, CreatedBy: &owner.id,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return node{ID: n.ID, SpaceID: n.SpaceID, Name: n.Name, Kind: "file"}, key
}

func (e *env) blobExists(key string) bool {
	_, err := e.store.Stat(context.Background(), key)
	return err == nil
}

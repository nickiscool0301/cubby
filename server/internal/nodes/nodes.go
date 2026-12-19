// Package nodes is the file/folder tree: listing, folder creation, rename,
// move, delete. Authorization is a space-membership JOIN inside the SQL
// (see queries/nodes.sql), so a node you may not see simply doesn't exist.
package nodes

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"cubby/internal/blob"
	"cubby/internal/db"
)

var (
	ErrNotFound         = errors.New("not found")
	ErrInvalidMove      = errors.New("cannot move a folder into itself or its descendants")
	ErrCannotDeleteRoot = errors.New("space roots cannot be deleted")
	ErrNotFolder        = errors.New("target is not a folder")
	ErrInvalidName      = errors.New("invalid name")
	ErrInvalidPolicy    = errors.New("invalid on_conflict")
)

// ConflictError is returned when the name is taken and the policy says fail
// (or replace is impossible, e.g. a folder is in the way).
type ConflictError struct{ Existing Node }

func (e *ConflictError) Error() string { return "name conflict" }

type Policy string

const (
	Fail     Policy = "fail"
	Replace  Policy = "replace"
	KeepBoth Policy = "keep_both"
)

func ParsePolicy(s string) (Policy, error) {
	switch Policy(s) {
	case "":
		return Fail, nil
	case Fail, Replace, KeepBoth:
		return Policy(s), nil
	}
	return "", ErrInvalidPolicy
}

// Node is the JSON shape of a file or folder.
type Node struct {
	ID        uuid.UUID  `json:"id"`
	SpaceID   uuid.UUID  `json:"space_id"`
	ParentID  *uuid.UUID `json:"parent_id"`
	Kind      string     `json:"kind"`
	Name      string     `json:"name"`
	Size      *int64     `json:"size,omitempty"`
	MimeType  *string    `json:"mime_type,omitempty"`
	CreatedBy uuid.UUID  `json:"created_by"` // zero UUID for the Shared root
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	BlobKey   *string    `json:"-"`
}

func fromDB(n db.Node) Node {
	out := Node{
		ID: n.ID, SpaceID: n.SpaceID, ParentID: n.ParentID, Kind: n.Kind, Name: n.Name,
		Size: n.Size, MimeType: n.MimeType, CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt, BlobKey: n.BlobKey,
	}
	if n.CreatedBy != nil {
		out.CreatedBy = *n.CreatedBy
	}
	return out
}

type PathItem struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

type Space struct {
	ID     uuid.UUID `json:"id"`
	Kind   string    `json:"kind"`
	Name   string    `json:"name"`
	RootID uuid.UUID `json:"root_id"`
}

type Service struct {
	pool  *pgxpool.Pool
	q     *db.Queries
	store blob.Store
	log   *zap.Logger
}

func NewService(pool *pgxpool.Pool, store blob.Store, log *zap.Logger) *Service {
	return &Service{pool: pool, q: db.New(pool), store: store, log: log}
}

func ValidName(name string) error {
	if strings.TrimSpace(name) == "" || len(name) > 255 || name == "." || name == ".." ||
		strings.ContainsAny(name, "/\x00") {
		return ErrInvalidName
	}
	return nil
}

func (s *Service) Spaces(ctx context.Context, userID uuid.UUID) ([]Space, error) {
	rows, err := s.q.ListSpacesForUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]Space, len(rows))
	for i, r := range rows {
		out[i] = Space{ID: r.ID, Kind: r.Kind, Name: r.Name, RootID: r.RootID}
	}
	return out, nil
}

func (s *Service) get(ctx context.Context, q *db.Queries, userID, id uuid.UUID) (db.Node, error) {
	n, err := q.GetNodeForUser(ctx, db.GetNodeForUserParams{UserID: userID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return db.Node{}, ErrNotFound
	}
	return n, err
}

func (s *Service) Get(ctx context.Context, userID, id uuid.UUID) (Node, error) {
	n, err := s.get(ctx, s.q, userID, id)
	return fromDB(n), err
}

// GetWithPath returns the node plus its breadcrumb (root first, node last).
func (s *Service) GetWithPath(ctx context.Context, userID, id uuid.UUID) (Node, []PathItem, error) {
	n, err := s.Get(ctx, userID, id)
	if err != nil {
		return Node{}, nil, err
	}
	rows, err := s.q.GetPath(ctx, id)
	if err != nil {
		return Node{}, nil, err
	}
	path := make([]PathItem, len(rows))
	for i, r := range rows {
		path[i] = PathItem{ID: r.ID, Name: r.Name}
	}
	return n, path, nil
}

func (s *Service) Children(ctx context.Context, userID, id uuid.UUID) ([]Node, error) {
	parent, err := s.get(ctx, s.q, userID, id)
	if err != nil {
		return nil, err
	}
	if parent.Kind != "folder" {
		return nil, ErrNotFolder
	}
	rows, err := s.q.ListChildren(ctx, db.ListChildrenParams{UserID: userID, ParentID: &id})
	if err != nil {
		return nil, err
	}
	out := make([]Node, len(rows))
	for i, r := range rows {
		out[i] = fromDB(r)
	}
	return out, nil
}

// Summary counts everything below a folder (what the delete dialog shows).
// For a file it is just the file itself.
func (s *Service) Summary(ctx context.Context, userID, id uuid.UUID) (items, bytes int64, err error) {
	n, err := s.get(ctx, s.q, userID, id)
	if err != nil {
		return 0, 0, err
	}
	if n.Kind == "file" {
		var size int64
		if n.Size != nil {
			size = *n.Size
		}
		return 1, size, nil
	}
	r, err := s.q.SubtreeSummary(ctx, &id)
	return r.Items, r.Bytes, err
}

func (s *Service) CreateFolder(ctx context.Context, userID, parentID uuid.UUID, name string, policy Policy) (Node, error) {
	if err := ValidName(name); err != nil {
		return Node{}, err
	}
	var out Node
	var removed []string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		parent, err := s.get(ctx, q, userID, parentID)
		if err != nil {
			return err
		}
		if parent.Kind != "folder" {
			return ErrNotFolder
		}
		// Replacing a folder with a folder is a no-op: hand back the existing one.
		if ex, err := q.GetChildByName(ctx, db.GetChildByNameParams{ParentID: &parentID, Name: name}); err == nil &&
			policy == Replace && ex.Kind == "folder" {
			out = fromDB(ex)
			return nil
		}
		final, replaced, err := place(ctx, q, parentID, name, policy, uuid.Nil, "folder")
		if err != nil {
			return err
		}
		if replaced != nil {
			if removed, err = deleteRow(ctx, q, *replaced); err != nil {
				return err
			}
		}
		n, err := q.InsertNode(ctx, db.InsertNodeParams{
			ID: uuid.Must(uuid.NewV7()), SpaceID: parent.SpaceID, ParentID: &parentID,
			Kind: "folder", Name: final, CreatedBy: &userID,
		})
		out = fromDB(n)
		return err
	})
	if err != nil {
		return Node{}, mapUnique(err)
	}
	s.removeBlobs(ctx, removed)
	return out, nil
}

type UpdateParams struct {
	Name     *string
	ParentID *uuid.UUID
	Policy   Policy
}

// Update renames and/or moves a node (also across spaces).
func (s *Service) Update(ctx context.Context, userID, id uuid.UUID, p UpdateParams) (Node, error) {
	if p.Name != nil {
		if err := ValidName(*p.Name); err != nil {
			return Node{}, err
		}
	}
	var out Node
	var removed []string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if err := q.LockTree(ctx); err != nil {
			return err
		}
		node, err := s.get(ctx, q, userID, id)
		if err != nil {
			return err
		}
		if node.ParentID == nil {
			return ErrInvalidMove // roots are fixed
		}
		newParent := *node.ParentID
		if p.ParentID != nil {
			newParent = *p.ParentID
		}
		target, err := s.get(ctx, q, userID, newParent)
		if err != nil {
			return err
		}
		if target.Kind != "folder" {
			return ErrNotFolder
		}
		if node.Kind == "folder" && newParent != *node.ParentID {
			anc, err := q.GetPath(ctx, newParent)
			if err != nil {
				return err
			}
			for _, a := range anc {
				if a.ID == node.ID {
					return ErrInvalidMove
				}
			}
		}
		name := node.Name
		if p.Name != nil {
			name = *p.Name
		}
		if name == node.Name && newParent == *node.ParentID {
			out = fromDB(node)
			return nil
		}
		final, replaced, err := place(ctx, q, newParent, name, p.Policy, node.ID, node.Kind)
		if err != nil {
			return err
		}
		if replaced != nil {
			if removed, err = deleteRow(ctx, q, *replaced); err != nil {
				return err
			}
		}
		moved, err := q.UpdateNodeLocation(ctx, db.UpdateNodeLocationParams{ID: node.ID, Name: final, ParentID: &newParent})
		if err != nil {
			return err
		}
		if target.SpaceID != node.SpaceID {
			if err := q.SetSubtreeSpace(ctx, db.SetSubtreeSpaceParams{ID: node.ID, SpaceID: target.SpaceID}); err != nil {
				return err
			}
			moved.SpaceID = target.SpaceID
		}
		out = fromDB(moved)
		return nil
	})
	if err != nil {
		return Node{}, mapUnique(err)
	}
	s.removeBlobs(ctx, removed)
	return out, nil
}

// Delete permanently removes a node and everything below it. DB rows go
// first (one transaction); blob files after, so a crash leaves orphan files
// (wasted space) rather than rows pointing at missing blobs.
func (s *Service) Delete(ctx context.Context, userID, id uuid.UUID) error {
	var keys []string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		n, err := s.get(ctx, q, userID, id)
		if err != nil {
			return err
		}
		if n.ParentID == nil {
			return ErrCannotDeleteRoot
		}
		if keys, err = q.ListSubtreeBlobKeys(ctx, id); err != nil {
			return err
		}
		return q.DeleteSubtree(ctx, id)
	})
	if err != nil {
		return err
	}
	s.removeBlobs(ctx, keys)
	return nil
}

// place decides the final name for `name` inside parentID under a conflict
// policy. selfID is the node being renamed/moved (uuid.Nil for new nodes).
// If replaced is non-nil the caller must delete that row in the same tx.
func place(ctx context.Context, q *db.Queries, parentID uuid.UUID, name string, policy Policy, selfID uuid.UUID, kind string) (final string, replaced *db.Node, err error) {
	ex, err := q.GetChildByName(ctx, db.GetChildByNameParams{ParentID: &parentID, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return name, nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	if ex.ID == selfID {
		return name, nil, nil
	}
	switch policy {
	case KeepBoth:
		for i := 1; ; i++ {
			cand := keepBothName(name, kind, i)
			_, err := q.GetChildByName(ctx, db.GetChildByNameParams{ParentID: &parentID, Name: cand})
			if errors.Is(err, pgx.ErrNoRows) {
				return cand, nil, nil
			}
			if err != nil {
				return "", nil, err
			}
		}
	case Replace:
		// Only file-over-file is replaceable; never silently delete a folder tree.
		if ex.Kind == "file" && kind == "file" {
			return name, &ex, nil
		}
	}
	return "", nil, &ConflictError{Existing: fromDB(ex)}
}

// keepBothName: "photo.jpg" -> "photo (1).jpg"; folders get the suffix at the end.
func keepBothName(name, kind string, n int) string {
	if kind == "file" {
		ext := path.Ext(name)
		if base := strings.TrimSuffix(name, ext); base != "" {
			return fmt.Sprintf("%s (%d)%s", base, n, ext)
		}
	}
	return fmt.Sprintf("%s (%d)", name, n)
}

// deleteRow removes a (file) node row and returns its blob key for cleanup after commit.
func deleteRow(ctx context.Context, q *db.Queries, n db.Node) ([]string, error) {
	var keys []string
	if n.BlobKey != nil {
		keys = append(keys, *n.BlobKey)
	}
	return keys, q.DeleteNode(ctx, n.ID)
}

// removeBlobs deletes blob + thumbnail files, logging (not failing) on error.
func (s *Service) removeBlobs(ctx context.Context, keys []string) {
	ctx = context.WithoutCancel(ctx) // finish cleanup even if the client hung up
	for _, k := range keys {
		for _, key := range []string{k, blob.ThumbKey(k)} {
			if err := s.store.Delete(ctx, key); err != nil {
				s.log.Warn("delete blob", zap.String("key", key), zap.Error(err))
			}
		}
	}
}

// mapUnique turns a lost race on UNIQUE(parent_id, name) into a conflict-ish
// error the caller can surface instead of a 500.
func mapUnique(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return &ConflictError{}
	}
	return err
}

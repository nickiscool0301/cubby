package nodes

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"cubby/internal/db"
	"cubby/internal/upload"
)

// UploadRepo implements upload.Repo on top of the same SQL.
type UploadRepo struct {
	pool *pgxpool.Pool
	q    *db.Queries
	svc  *Service
}

var _ upload.Repo = (*UploadRepo)(nil)

func NewUploadRepo(pool *pgxpool.Pool, svc *Service) *UploadRepo {
	return &UploadRepo{pool: pool, q: db.New(pool), svc: svc}
}

func toUploadNode(n Node) upload.Node {
	return upload.Node{
		ID: n.ID, SpaceID: n.SpaceID, ParentID: n.ParentID, Kind: n.Kind, Name: n.Name,
		Size: n.Size, MimeType: n.MimeType, CreatedBy: n.CreatedBy, CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt,
	}
}

func toUpload(u db.Upload) upload.Upload {
	return upload.Upload{
		ID: u.ID, UserID: u.UserID, ParentID: u.ParentID, Name: u.Name, Size: u.Size,
		PartSize: int(u.PartSize), PartCount: int(u.PartCount),
		OnConflict: upload.ConflictPolicy(u.OnConflict), Status: upload.Status(u.Status),
		CreatedAt: u.CreatedAt, UpdatedAt: u.UpdatedAt,
	}
}

func (r *UploadRepo) CheckWritableFolder(ctx context.Context, userID, folderID uuid.UUID) error {
	n, err := r.svc.get(ctx, r.q, userID, folderID)
	if err != nil || n.Kind != "folder" {
		return upload.ErrNotFound
	}
	return nil
}

func (r *UploadRepo) FindChild(ctx context.Context, parentID uuid.UUID, name string) (*upload.Node, error) {
	n, err := r.q.GetChildByName(ctx, db.GetChildByNameParams{ParentID: &parentID, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	un := toUploadNode(fromDB(n))
	return &un, nil
}

func (r *UploadRepo) CreateUpload(ctx context.Context, u upload.Upload) error {
	return r.q.CreateUpload(ctx, db.CreateUploadParams{
		ID: u.ID, UserID: u.UserID, ParentID: u.ParentID, Name: u.Name, Size: u.Size,
		PartSize: int32(u.PartSize), PartCount: int32(u.PartCount),
		OnConflict: string(u.OnConflict), Status: string(u.Status),
	})
}

func (r *UploadRepo) GetUpload(ctx context.Context, id, userID uuid.UUID) (upload.Upload, error) {
	u, err := r.q.GetUploadForUser(ctx, db.GetUploadForUserParams{ID: id, UserID: userID})
	if errors.Is(err, pgx.ErrNoRows) {
		return upload.Upload{}, upload.ErrNotFound
	}
	return toUpload(u), err
}

func (r *UploadRepo) SetStatus(ctx context.Context, id uuid.UUID, s upload.Status) error {
	return r.q.SetUploadStatus(ctx, db.SetUploadStatusParams{ID: id, Status: string(s)})
}

func (r *UploadRepo) RecordPart(ctx context.Context, uploadID uuid.UUID, p upload.Part) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		q := r.q.WithTx(tx)
		if err := q.UpsertUploadPart(ctx, db.UpsertUploadPartParams{
			UploadID: uploadID, PartNumber: int32(p.Number), Size: int32(p.Size), Sha256: p.SHA256,
		}); err != nil {
			return err
		}
		return q.TouchUpload(ctx, uploadID)
	})
}

func (r *UploadRepo) ListParts(ctx context.Context, uploadID uuid.UUID) ([]upload.Part, error) {
	rows, err := r.q.ListUploadParts(ctx, uploadID)
	if err != nil {
		return nil, err
	}
	out := make([]upload.Part, len(rows))
	for i, p := range rows {
		out[i] = upload.Part{Number: int(p.PartNumber), Size: int(p.Size), SHA256: p.Sha256}
	}
	return out, nil
}

func (r *UploadRepo) DeleteUpload(ctx context.Context, id uuid.UUID) error {
	return r.q.DeleteUpload(ctx, id)
}

func (r *UploadRepo) ListAbandoned(ctx context.Context, olderThan time.Time) ([]upload.Upload, error) {
	rows, err := r.q.ListAbandonedUploads(ctx, olderThan)
	if err != nil {
		return nil, err
	}
	out := make([]upload.Upload, len(rows))
	for i, u := range rows {
		out[i] = toUpload(u)
	}
	return out, nil
}

// Finalize applies the conflict policy and inserts (or repoints) the file
// node in one transaction. It returns the old blob key when replacing.
func (r *UploadRepo) Finalize(ctx context.Context, p upload.FinalizeParams) (upload.Node, string, error) {
	var out Node
	var oldKey string
	u := p.Upload
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		q := r.q.WithTx(tx)
		parent, err := r.svc.get(ctx, q, u.UserID, u.ParentID)
		if err != nil || parent.Kind != "folder" {
			return upload.ErrNotFound
		}
		size, mime, key := u.Size, p.MimeType, p.BlobKey
		final, replaced, err := place(ctx, q, parent.ID, u.Name, Policy(u.OnConflict), uuid.Nil, "file")
		if err != nil {
			var ce *ConflictError
			if errors.As(err, &ce) {
				return upload.ErrNameConflict
			}
			return err
		}
		if replaced != nil {
			// Keep the node's identity; just point it at the new blob.
			if replaced.BlobKey != nil {
				oldKey = *replaced.BlobKey
			}
			n, err := q.ReplaceNodeBlob(ctx, db.ReplaceNodeBlobParams{
				ID: replaced.ID, BlobKey: &key, Size: &size, MimeType: &mime, Sha256: p.SHA256, CreatedBy: &u.UserID,
			})
			out = fromDB(n)
			if err != nil {
				return err
			}
		} else {
			n, err := q.InsertNode(ctx, db.InsertNodeParams{
				ID: uuid.Must(uuid.NewV7()), SpaceID: parent.SpaceID, ParentID: &parent.ID, Kind: "file", Name: final,
				BlobKey: &key, Size: &size, MimeType: &mime, Sha256: p.SHA256, CreatedBy: &u.UserID,
			})
			if err != nil {
				return err
			}
			out = fromDB(n)
		}
		return q.SetUploadStatus(ctx, db.SetUploadStatusParams{ID: u.ID, Status: string(upload.StatusDone)})
	})
	if err != nil {
		if err = mapUnique(err); errors.As(err, new(*ConflictError)) {
			return upload.Node{}, "", upload.ErrNameConflict
		}
		return upload.Node{}, "", err
	}
	return toUploadNode(out), oldKey, nil
}

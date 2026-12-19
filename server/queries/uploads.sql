-- name: CreateUpload :exec
INSERT INTO uploads (id, user_id, parent_id, name, size, part_size, part_count, on_conflict, status)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: GetUploadForUser :one
SELECT * FROM uploads WHERE id = $1 AND user_id = $2;

-- name: SetUploadStatus :exec
UPDATE uploads SET status = $2, updated_at = now() WHERE id = $1;

-- name: UpsertUploadPart :exec
INSERT INTO upload_parts (upload_id, part_number, size, sha256) VALUES ($1, $2, $3, $4)
ON CONFLICT (upload_id, part_number) DO UPDATE SET size = EXCLUDED.size, sha256 = EXCLUDED.sha256;

-- name: TouchUpload :exec
UPDATE uploads SET updated_at = now() WHERE id = $1;

-- name: ListUploadParts :many
SELECT * FROM upload_parts WHERE upload_id = $1 ORDER BY part_number;

-- name: DeleteUpload :exec
DELETE FROM uploads WHERE id = $1;

-- name: ListAbandonedUploads :many
SELECT * FROM uploads WHERE status IN ('open','completing') AND updated_at < $1;

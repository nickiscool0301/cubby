-- name: InsertNode :one
INSERT INTO nodes (id, space_id, parent_id, kind, name, blob_key, size, mime_type, sha256, created_by)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING *;

-- Authorization lives in the JOIN: a node is visible only to members of its space.
-- name: GetNodeForUser :one
SELECT n.* FROM nodes n
JOIN space_members m ON m.space_id = n.space_id AND m.user_id = @user_id
WHERE n.id = @id;

-- name: GetChildByName :one
SELECT * FROM nodes WHERE parent_id = $1 AND name = $2;

-- name: ListChildren :many
SELECT n.* FROM nodes n
JOIN space_members m ON m.space_id = n.space_id AND m.user_id = @user_id
WHERE n.parent_id = @parent_id
ORDER BY (n.kind = 'folder') DESC, lower(n.name), n.name;

-- Ancestors of a node including itself, root first.
-- name: GetPath :many
WITH RECURSIVE p AS (
  SELECT id, parent_id, name, 0 AS depth FROM nodes WHERE nodes.id = $1
  UNION ALL
  SELECT n.id, n.parent_id, n.name, p.depth + 1 FROM nodes n JOIN p ON n.id = p.parent_id
)
SELECT id, name FROM p ORDER BY depth DESC;

-- name: SubtreeSummary :one
WITH RECURSIVE t AS (
  SELECT nodes.id, nodes.size FROM nodes WHERE nodes.parent_id = $1
  UNION ALL
  SELECT n.id, n.size FROM nodes n JOIN t ON n.parent_id = t.id
)
SELECT count(*)::bigint AS items, COALESCE(sum(size), 0)::bigint AS bytes FROM t;

-- name: SetSubtreeSpace :exec
WITH RECURSIVE t AS (
  SELECT id FROM nodes WHERE nodes.id = @id
  UNION ALL
  SELECT n.id FROM nodes n JOIN t ON n.parent_id = t.id
)
UPDATE nodes SET space_id = @space_id WHERE nodes.id IN (SELECT id FROM t);

-- name: ListSubtreeBlobKeys :many
WITH RECURSIVE t AS (
  SELECT id FROM nodes WHERE nodes.id = $1
  UNION ALL
  SELECT n.id FROM nodes n JOIN t ON n.parent_id = t.id
)
SELECT blob_key::text AS blob_key FROM nodes WHERE nodes.id IN (SELECT id FROM t) AND blob_key IS NOT NULL;

-- One statement, so the parent_id FK is checked after every row is gone.
-- name: DeleteSubtree :exec
WITH RECURSIVE t AS (
  SELECT id FROM nodes WHERE nodes.id = $1
  UNION ALL
  SELECT n.id FROM nodes n JOIN t ON n.parent_id = t.id
)
DELETE FROM nodes WHERE nodes.id IN (SELECT id FROM t);

-- name: UpdateNodeLocation :one
UPDATE nodes SET name = @name, parent_id = @parent_id, updated_at = now()
WHERE id = @id RETURNING *;

-- name: ReplaceNodeBlob :one
UPDATE nodes SET blob_key = @blob_key, size = @size, mime_type = @mime_type, sha256 = @sha256,
  created_by = @created_by, updated_at = now()
WHERE id = @id RETURNING *;

-- name: DeleteNode :exec
DELETE FROM nodes WHERE id = $1;

-- Serialises tree-shape changes so two concurrent moves cannot create a cycle.
-- name: LockTree :exec
SELECT pg_advisory_xact_lock(7349001);

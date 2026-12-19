-- name: CreateSpace :exec
INSERT INTO spaces (id, kind, name, root_id) VALUES ($1, $2, $3, $4);

-- name: AddSpaceMember :exec
INSERT INTO space_members (space_id, user_id) VALUES ($1, $2)
ON CONFLICT DO NOTHING;

-- name: GetSharedSpace :one
SELECT * FROM spaces WHERE kind = 'shared';

-- name: ListSpacesForUser :many
SELECT s.* FROM spaces s
JOIN space_members m ON m.space_id = s.id
WHERE m.user_id = $1
ORDER BY (s.kind = 'personal') DESC, s.name;

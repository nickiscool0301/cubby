-- +goose Up
CREATE TABLE users (
  id            uuid PRIMARY KEY,
  username      text UNIQUE NOT NULL,
  password_hash text NOT NULL,
  is_admin      boolean NOT NULL DEFAULT false,
  created_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sessions (
  token_hash   bytea PRIMARY KEY,
  user_id      uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  created_at   timestamptz NOT NULL DEFAULT now(),
  expires_at   timestamptz NOT NULL,
  last_seen_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX sessions_user_idx ON sessions (user_id);
CREATE INDEX sessions_expires_idx ON sessions (expires_at);

CREATE TABLE spaces (
  id      uuid PRIMARY KEY,
  kind    text NOT NULL CHECK (kind IN ('personal','shared')),
  name    text NOT NULL,
  root_id uuid NOT NULL -- FK to nodes added below (spaces and nodes reference each other)
);
-- At most one Shared space.
CREATE UNIQUE INDEX spaces_one_shared ON spaces (kind) WHERE kind = 'shared';

CREATE TABLE space_members (
  space_id uuid NOT NULL REFERENCES spaces ON DELETE CASCADE,
  user_id  uuid NOT NULL REFERENCES users  ON DELETE CASCADE,
  PRIMARY KEY (space_id, user_id)
);
CREATE INDEX space_members_user_idx ON space_members (user_id);

CREATE TABLE nodes (
  id         uuid PRIMARY KEY,
  space_id   uuid NOT NULL REFERENCES spaces,
  parent_id  uuid REFERENCES nodes,
  kind       text NOT NULL CHECK (kind IN ('folder','file')),
  name       text NOT NULL,
  blob_key   text,
  size       bigint,
  mime_type  text,
  sha256     bytea,
  -- Nullable (deviation from DESIGN §5): the Shared root is created by the
  -- migration before any user exists.
  created_by uuid REFERENCES users,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (parent_id, name)
);
CREATE INDEX nodes_space_idx ON nodes (space_id);

-- Deferred so a space and its root node can be inserted in one transaction.
ALTER TABLE spaces ADD CONSTRAINT spaces_root_fk
  FOREIGN KEY (root_id) REFERENCES nodes (id) DEFERRABLE INITIALLY DEFERRED;

CREATE TABLE uploads (
  id          uuid PRIMARY KEY,
  user_id     uuid NOT NULL REFERENCES users,
  -- CASCADE: deleting a folder must not fail because an upload targets it.
  parent_id   uuid NOT NULL REFERENCES nodes ON DELETE CASCADE,
  name        text NOT NULL,
  size        bigint NOT NULL,
  part_size   int NOT NULL,
  part_count  int NOT NULL,
  on_conflict text NOT NULL CHECK (on_conflict IN ('fail','replace','keep_both')),
  status      text NOT NULL CHECK (status IN ('open','completing','done','aborted')),
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX uploads_updated_idx ON uploads (updated_at);

CREATE TABLE upload_parts (
  upload_id   uuid NOT NULL REFERENCES uploads ON DELETE CASCADE,
  part_number int  NOT NULL,
  size        int  NOT NULL,
  sha256      bytea NOT NULL,
  PRIMARY KEY (upload_id, part_number)
);

-- Create the Shared space and its root folder.
-- +goose StatementBegin
DO $$
DECLARE
  sid uuid := gen_random_uuid();
  rid uuid := gen_random_uuid();
BEGIN
  IF NOT EXISTS (SELECT 1 FROM spaces WHERE kind = 'shared') THEN
    INSERT INTO spaces (id, kind, name, root_id) VALUES (sid, 'shared', 'Shared', rid);
    INSERT INTO nodes (id, space_id, parent_id, kind, name) VALUES (rid, sid, NULL, 'folder', 'Shared');
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE upload_parts, uploads, space_members, sessions CASCADE;
ALTER TABLE spaces DROP CONSTRAINT spaces_root_fk;
DROP TABLE nodes, spaces, users CASCADE;

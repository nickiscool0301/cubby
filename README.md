# Cubby

A self-hosted file server for a household. I run it on a Mac mini at home so my partner and I can keep photos, videos, documents and code somewhere we own, and get to them from our phones.

It's built from scratch in Go, mostly as a way to learn how storage systems work under the hood.

## Features

- A private space for each person, plus one shared space
- Nested folders with rename, move (including between spaces) and delete
- Uploads up to 5 GB, sent in parallel chunks and resumable if the connection drops
- Previews for images, video, PDF and source code; everything else downloads
- Works well in iPhone Safari and can be added to the home screen
- Reachable only over Tailscale; nothing is exposed to the internet

## Stack

| Layer    | Choice |
|----------|--------|
| API      | Go 1.27, standard library `net/http`, no framework |
| Database | Postgres 18 with `pgx`, `sqlc` and `goose` migrations |
| Files    | Plain files on an external APFS drive |
| Web      | React, Vite, TypeScript, Tailwind, TanStack Query |
| Proxy    | Caddy |
| Runtime  | Docker Compose, with `tailscale serve` for HTTPS |

## How it works

```
phone ──HTTPS──► tailscale serve ──► Caddy ──┬── static web app
                                             └── /api ──► Go server ──┬── Postgres (metadata)
                                                                      └── external drive (files)
```

Postgres holds users, sessions, the folder tree and upload state. File contents live on the drive under random IDs, so renaming or moving a file is just a database update and odd file names never touch the filesystem.

### Uploads

Uploads follow the same shape as S3 multipart uploads:

1. `POST /api/uploads` creates an upload and a temp file sized to the whole file.
2. The browser splits the file into 8 MB parts and sends them four at a time with `PUT /api/uploads/{id}/parts/{n}`. Each part carries its SHA-256 and is written straight to its offset in the temp file, so parts can arrive in any order and nothing is held in memory.
3. If the connection drops, `GET /api/uploads/{id}` says which parts already arrived and the client sends the rest.
4. `POST /api/uploads/{id}/complete` checks every part is there, then renames the temp file into place and creates the file record in one transaction.

Abandoned uploads are cleaned up after 24 hours. Uploads are refused if the drive isn't mounted or free space would drop below 5 GB.

If a file with the same name already exists, the app asks whether to replace it or keep both.

### Security

- Accounts are created from the command line; there is no sign-up page.
- Passwords are hashed with argon2id. Sessions are random tokens stored hashed in Postgres and sent as `HttpOnly`, `Secure`, `SameSite=Lax` cookies.
- State-changing requests need a CSRF header and a matching `Origin`. Login attempts are rate limited.
- Every query is scoped to the spaces the user belongs to. Someone else's file returns 404, not 403.
- Uploaded files are served with `nosniff` and a sandboxing CSP, and HTML or SVG files always download instead of rendering, so an uploaded page can't run scripts as you.

## Running it

You need Docker Desktop, Tailscale, and an external drive formatted as APFS and named `Cubby`.

```sh
# mark the drive so the server refuses to write if it's ever unplugged
mkdir -p /Volumes/Cubby/cubby-data
touch /Volumes/Cubby/cubby-data/.cubby-volume

cp config.example.yaml config.yaml   # set server.public_origin to your Tailscale URL
cp .env.example .env                 # set the database password

make up
make user-add NAME=nick ADMIN=1

tailscale serve --bg 8080
```

Install Tailscale on your phone, open the Mac's Tailscale URL and add it to the home screen.

The Mac has to stay on: turn off sleep, enable restart after power failure, and set Docker Desktop to start at login.

### Configuration

Settings live in `config.yaml`. Any value can be overridden with an environment variable prefixed `CUBBY_`, for example `database.password` becomes `CUBBY_DATABASE_PASSWORD`. Secrets belong in `.env`, never in the YAML file.

### Managing users

```sh
make user-add NAME=alex
docker compose exec server cubby user passwd alex
docker compose exec server cubby user list
```

## Development

```sh
make dev-db       # Postgres on localhost:5432
make dev-server   # API on :8081, files in ./.devdata
make dev-web      # web app on :5173, proxies /api to the API
make test         # Go tests (integration tests start Postgres in Docker) and web tests
```

Run `make help` for the full list.

```
server/
  cmd/cubby/          CLI entry point: serve, migrate, user
  internal/auth/      passwords, sessions, CSRF, rate limiting
  internal/nodes/     folder tree and permissions
  internal/upload/    multipart upload protocol
  internal/blob/      file storage on disk
  internal/thumb/     thumbnails
  internal/httpapi/   routes and handlers
  migrations/         SQL schema
  queries/            SQL for sqlc
web/
  src/api/            typed API client
  src/upload/         chunked uploader
  src/routes/         pages
```

## Not done yet

- Backups
- Automatic camera roll upload from the phone
- S3 or MinIO as a storage backend
- Running on a public domain
- Background jobs for video transcoding and HEIC thumbnails
- Trash, share links, search

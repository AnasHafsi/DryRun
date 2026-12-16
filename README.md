# DryRun

Practice for cloud and DevOps certificates, on your phone or at a desk. You run it yourself,
and the people you invite log in with accounts you create.

First pack: AWS Certified Cloud Practitioner (CLF-C02), with 165 original questions.
Go, HTMX and SQLite. One 22 MB container, about 10 MB of memory.

## Quick start

You need Docker with the compose plugin.

    git clone https://github.com/AnasHafsi/DryRun.git && cd DryRun
    docker compose up -d --build
    docker compose logs dryrun

Open http://localhost:8000 and sign in as `admin` with the password printed in the logs. It is
generated and shown once; change it at `/password/`. Add the other people at `/admin/users/`.
There is no public sign-up.

Everything is stored in one Docker volume (`dryrun-data`). No `.env` file is needed. To change
anything, copy `.env.example` to `.env` and run `docker compose up -d` again.

A prebuilt image (amd64 and arm64) is published to `ghcr.io/anashafsi/dryrun`. To use it
instead of building, run `docker compose pull` and then `docker compose up -d`.

## Settings

All optional, set in `.env`:

| Variable | Default | What it does |
|---|---|---|
| `PORT` | `8000` | Port on the host |
| `ADMIN_USER`, `ADMIN_PASSWORD` | `admin`, generated | The first admin, created only when there are no users |
| `CSRF_TRUSTED_ORIGINS` | none | `https://your.host`, needed behind a TLS proxy |
| `HTTPS` | off | Set to `1` behind a TLS proxy: secure cookies, and the real client address for rate limiting |
| `TIME_ZONE` | `Europe/Paris` | Display time zone |
| `APP_NAME` | `DryRun` | Name shown in the header |
| `PACKS_DIR` | none | A folder of extra question packs |

There is no secret key to manage: sessions are random tokens stored in the database.

## Putting it on the internet

Use a reverse proxy that does TLS (Nginx Proxy Manager, Caddy, Traefik). TLS is also what lets
people install DryRun on their phone as an app. Point the proxy at the `dryrun` container on
port 8000, then set in `.env`:

    CSRF_TRUSTED_ORIGINS=https://dryrun.example.com
    HTTPS=1

and remove the `ports:` entry from `compose.yaml` if the proxy shares a Docker network with it.
Form posts are checked with the browser's `Origin` and `Sec-Fetch-Site` headers, so pages carry
no CSRF tokens.

## Admin

`/admin/` is for people marked as admin.

- **People:** add people (a password is generated if you leave it empty), reset passwords,
  disable, delete. The last admin can't be removed.
- **Questions:** search and filter, tick several and mark them reviewed or hide them, edit a
  question and its choices, or write a new one.
- **Question coverage:** `/c/<slug>/coverage/` counts questions per exam guide topic.

There is also a command line: `docker compose exec dryrun /dryrun user add NAME`, `user passwd NAME`,
`user list`.

## Updating

    git pull && docker compose up -d --build

The database is migrated and new questions are added at start. Existing questions and your
edits are kept.

## Backups

    docker compose exec dryrun /dryrun backup

Writes a consistent copy of the database to `backups/` inside the volume (the newest 14 are kept)
and is safe while the app runs. Copy them out of the volume, for example with
`docker compose cp dryrun:/data/backups ./backups`. Run it from cron for regular backups.
To restore, stop the app and put a backup file back as `dryrun.db` in the volume.

## Moving from the Python version

DryRun started as a Django app. To keep the people, passwords, answers, mock exams and
question edits from its database, run once, with the old file mounted:

    docker compose run --rm -v /path/to/db.sqlite3:/old.sqlite3:ro dryrun /dryrun import-django /old.sqlite3

The old file is only read. Passwords keep working and are upgraded to argon2id at the next login.
Running it twice is safe.

## Run without Docker (development)

You need Go 1.25 or newer.

    go run .
    go test ./...

Data goes to `./data` (set `DATA_DIR` to change it). The first admin password is printed at start.

## Question packs

`packs/<slug>/pack.json` describes the exam, `questions.json` holds the questions. They are
built into the program; point `PACKS_DIR` at a folder to add your own. At start, new questions
are added and existing ones are left alone, so admin edits survive. `dryrun import --update`
overwrites them from the files.

Questions must be original, written from official documentation. No exam dumps.
New ones show a "Not reviewed yet" flag until marked reviewed in the admin.
Each question has a `task` (exam guide topic, e.g. `3.4`).

## Login rate limiting

Five wrong passwords lock the client address, or that username, for 30 minutes.
With `HTTPS=1` the client address comes from `X-Real-IP`, which Nginx Proxy Manager and
Caddy-style proxies set themselves. In that setup only the proxy should reach the container:
don't publish its port to the internet, or a client could fake that header.
Unlock early: `docker compose exec dryrun /dryrun unlock`.

## Design

Fonts are self-hosted in `static/fonts/`: Bricolage Grotesque (interface) and Literata
(question text), both under the SIL Open Font License. Colours and spacing are CSS variables at
the top of `static/app.css`; green and red are only used to mean right and wrong.

## Licence

DryRun's own code and question packs are under the MIT licence (`LICENSE`).
Third-party files keep their own licences: the fonts (SIL Open Font License, texts in
`static/fonts/`), htmx (0BSD) and the Go modules listed in `go.mod`.
The questions are original and link to AWS documentation; they are not affiliated with or
endorsed by AWS.

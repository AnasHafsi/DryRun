# DryRun

A practice app for certification exams, built to be self-hosted with Docker. Quick rounds,
timed mock exams, a "review my mistakes" mode and per-topic progress, on a phone or a desktop.
First pack: AWS Certified Cloud Practitioner (CLF-C02), with 165 original questions. Django + HTMX, SQLite.

## Quick start

You need Docker with the compose plugin.

    git clone https://github.com/AnasHafsi/DryRun.git && cd DryRun
    docker compose up -d --build
    docker compose logs dryrun | grep -A4 "First run"

Open http://localhost:8000 and sign in with the `admin` account from the logs. The password is
generated and shown once; change it at `/password/`. Add the other people in `/admin/` (Users).
There is no public sign-up.

Everything is stored in one Docker volume (`dryrun-data`): the database and the secret key. No
`.env` file is needed. To change anything, copy `.env.example` to `.env` and run
`docker compose up -d` again.

A prebuilt image (amd64 and arm64) is published to `ghcr.io/anashafsi/dryrun`. To use it instead of
building, run `docker compose pull` and then `docker compose up -d`.

## Settings

All optional, set in `.env`:

| Variable | Default | What it does |
|---|---|---|
| `PORT` | `8000` | Port on the host |
| `ADMIN_USER`, `ADMIN_PASSWORD` | `admin`, generated | The first admin, created only when there are no users |
| `ALLOWED_HOSTS` | any | Hostnames the site answers to. Set it when the site is public |
| `CSRF_TRUSTED_ORIGINS` | none | `https://your.host`, needed behind a TLS proxy |
| `HTTPS` | off | Set to `1` behind a TLS proxy: secure cookies, and the real client IP for rate limiting |
| `SECRET_KEY` | generated | Kept in the data volume if you don't set it |
| `TIME_ZONE` | `Europe/Paris` | Display time zone |
| `WORKERS` | `2` | Web server processes |

## Putting it on the internet

Use a reverse proxy that does TLS (Nginx Proxy Manager, Caddy, Traefik). TLS is also what lets
people install DryRun on their phone as an app. Point the proxy at the `dryrun` container on
port 8000, then set in `.env`:

    ALLOWED_HOSTS=dryrun.example.com
    CSRF_TRUSTED_ORIGINS=https://dryrun.example.com
    HTTPS=1

and remove the `ports:` entry from `compose.yaml` if the proxy shares a Docker network with it.

## Updating

    git pull && docker compose up -d --build

Migrations and new questions are applied at start. Existing questions and your edits are kept.

## Backups

    docker compose exec dryrun python manage.py backup

Writes a consistent copy of the database to `backups/` inside the volume (the newest 14 are kept)
and is safe while the app runs. Copy them out of the volume, for example with
`docker compose cp dryrun:/data/backups ./backups`. Run it from cron for regular backups.
To restore, stop the app and put a backup file back as `db.sqlite3` in the volume.

## Run without Docker (development)

    python3 -m venv .venv && .venv/bin/pip install -r requirements.txt
    export DEBUG=1
    .venv/bin/python manage.py migrate
    .venv/bin/python manage.py import_packs
    .venv/bin/python manage.py createsuperuser
    .venv/bin/python manage.py runserver

Tests: `DEBUG=1 .venv/bin/python manage.py test`

## Question packs

`packs/<slug>/pack.json` describes the exam, `questions.json` holds the questions.
`import_packs` adds new questions and leaves existing ones alone, so admin edits
survive. `import_packs --update` overwrites them from the files.

Questions must be original, written from official documentation. No exam dumps.
New ones show "not reviewed yet" until marked reviewed in the admin.
Each question has a `task` (exam guide topic, e.g. `3.4`); staff see the per-topic count at `/c/<slug>/coverage/`.

## Login rate limiting

django-axes: 5 wrong passwords lock the client IP and that username for 30 minutes.
With `HTTPS=1` (behind a reverse proxy) the client IP comes from `X-Real-IP`, which Nginx Proxy
Manager and Caddy-style proxies set themselves. In that setup only the proxy should reach the
container: don't publish its port to the internet, or a client could fake that header.
Unlock early: `docker compose exec dryrun python manage.py axes_reset`.

## Design

Fonts are self-hosted in `quiz/static/quiz/fonts/`: Bricolage Grotesque (interface) and
Literata (question text), both under the SIL Open Font License. Colours and spacing are
CSS variables at the top of `quiz/static/quiz/app.css`; green and red are only used to
mean right and wrong.

## Licence

DryRun's own code and question packs are under the MIT licence (`LICENSE`).
Third-party files keep their own licences: the fonts (SIL Open Font License, texts in
`quiz/static/quiz/fonts/`), htmx (0BSD) and the Python dependencies in `requirements.txt`.
The questions are original and link to AWS documentation; they are not affiliated with or
endorsed by AWS.

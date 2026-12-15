# DryRun (working name)

Practice app for certification exams. Django + HTMX. First pack: AWS Cloud Practitioner (CLF-C02).

## Run locally

    python3 -m venv .venv && .venv/bin/pip install -r requirements.txt
    export DEBUG=1
    mkdir -p data
    .venv/bin/python manage.py migrate
    .venv/bin/python manage.py import_packs
    .venv/bin/python manage.py createsuperuser
    .venv/bin/python manage.py runserver 127.0.0.1:8010

Tests: `DEBUG=1 .venv/bin/python manage.py test`

Add people in `/admin/` (Users). There is no public sign-up. Users change their own password at `/password/`.

## Question packs

`packs/<slug>/pack.json` describes the exam, `questions.json` holds the questions.
`import_packs` adds new questions and leaves existing ones alone, so admin edits
survive. `import_packs --update` overwrites them from the files.

Questions must be original, written from official documentation. No exam dumps.
New ones show "not reviewed yet" until marked reviewed in the admin.
Each question has a `task` (exam guide topic, e.g. `3.4`); staff see the per-topic count at `/c/<slug>/coverage/`.

## Login rate limiting

django-axes: 5 wrong passwords lock the client IP and that username for 30 minutes.
Behind the proxy (`HTTPS=1`) the client IP comes from `X-Real-IP`, which Nginx Proxy
Manager sets itself. Only expose the container through NPM, never publish its port,
or a client could fake that header. Unlock early: `docker exec dryrun python manage.py axes_reset`.

## Not done yet

- Deployment: needs a `.env`, a `data/` folder writable by uid 1000, and a TLS
  reverse proxy (required to install on a phone as an app).
- Backups of `data/db.sqlite3`.
- CKA/CKAD hands-on labs.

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

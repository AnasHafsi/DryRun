#!/bin/sh
# Container start: set up the database, load the question packs, create the first
# admin if there are no users yet, then run the web server.
set -e
python manage.py migrate --noinput
python manage.py import_packs
python manage.py bootstrap
exec gunicorn config.wsgi --bind 0.0.0.0:8000 --workers "${WORKERS:-2}" --access-logfile -

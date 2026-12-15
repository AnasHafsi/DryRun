import sqlite3
from datetime import datetime
from pathlib import Path

from django.conf import settings
from django.core.management.base import BaseCommand


class Command(BaseCommand):
    help = "Write a consistent copy of the database to <data dir>/backups/ (safe while the app runs)."

    def add_arguments(self, parser):
        parser.add_argument("--keep", type=int, default=14, help="How many backups to keep (default 14).")

    def handle(self, *args, keep, **options):
        source = Path(settings.DATABASES["default"]["NAME"])
        folder = source.parent / "backups"
        folder.mkdir(exist_ok=True)
        target = folder / f"db-{datetime.now():%Y%m%d-%H%M%S}.sqlite3"
        src, dst = sqlite3.connect(source), sqlite3.connect(target)
        with dst:
            src.backup(dst)
        src.close(); dst.close()
        for old in sorted(folder.glob("db-*.sqlite3"))[:-keep]:
            old.unlink()
        self.stdout.write(f"Backup written: {target}")

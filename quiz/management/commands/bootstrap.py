import os
import secrets

from django.contrib.auth import get_user_model
from django.core.management.base import BaseCommand


class Command(BaseCommand):
    help = "First run only: create an admin account when the database has no users."

    def handle(self, *args, **options):
        User = get_user_model()
        if User.objects.exists():
            return
        username = os.environ.get("ADMIN_USER", "admin")
        password = os.environ.get("ADMIN_PASSWORD")
        generated = not password
        if generated:
            password = secrets.token_urlsafe(12)
        User.objects.create_superuser(username=username, password=password)
        self.stdout.write("")
        self.stdout.write("=" * 60)
        self.stdout.write(f"  First run: admin account created")
        self.stdout.write(f"  Username: {username}")
        if generated:
            self.stdout.write(f"  Password: {password}")
            self.stdout.write("  (shown once. Change it at /password/ after signing in.)")
        else:
            self.stdout.write("  Password: the ADMIN_PASSWORD you set")
        self.stdout.write("=" * 60)
        self.stdout.write("")

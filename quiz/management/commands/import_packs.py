"""Load question packs from packs/<slug>/{pack,questions}.json.

New questions are added. Existing ones are left alone, so edits made in the
admin survive; use --update to overwrite them from the files.
"""
import json

from django.conf import settings
from django.core.management.base import BaseCommand, CommandError
from django.db import transaction

from quiz.models import Certification, Question, Task

PACK_FIELDS = ["name", "code", "exam_questions", "exam_minutes", "pass_percent"]


def validate(item):
    choices = item["choices"]
    right = sum(bool(c.get("correct")) for c in choices)
    if len(choices) < 4 or not 0 < right < len(choices):
        raise CommandError(f"{item['key']}: need 4+ choices with some right and some wrong")


class Command(BaseCommand):
    help = "Import question packs"

    def add_arguments(self, parser):
        parser.add_argument("--update", action="store_true", help="overwrite existing questions")

    @transaction.atomic
    def handle(self, *args, update, **options):
        for folder in sorted((settings.BASE_DIR / "packs").iterdir()):
            if not folder.is_dir():
                continue
            pack = json.loads((folder / "pack.json").read_text())
            cert, _ = Certification.objects.update_or_create(
                slug=folder.name, defaults={f: pack[f] for f in PACK_FIELDS}
            )
            domains = {}
            for d in pack["domains"]:
                domains[d["number"]], _ = cert.domains.update_or_create(
                    number=d["number"], defaults={"name": d["name"], "weight": d["weight"]}
                )
            tasks = {}
            for t in pack.get("tasks", []):
                domain = domains[int(t["code"].split(".")[0])]
                tasks[t["code"]], _ = Task.objects.update_or_create(
                    domain=domain, code=t["code"], defaults={"title": t["title"]}
                )
            added = changed = 0
            for item in json.loads((folder / "questions.json").read_text()):
                validate(item)
                question = Question.objects.filter(key=item["key"]).first()
                task = tasks.get(item.get("task"))
                if item.get("task") and not task:
                    raise CommandError(f"{item['key']}: unknown task {item['task']}")
                if task and task.domain_id != domains[item["domain"]].pk:
                    raise CommandError(f"{item['key']}: task {task.code} is not in domain {item['domain']}")
                if question and not update:
                    if task and question.task_id is None:  # fill in only, never overwrite edits
                        question.task = task
                        question.save(update_fields=["task"])
                    continue
                fields = {
                    "domain": domains[item["domain"]],
                    "text": item["text"],
                    "explanation": item["explanation"],
                    "source_url": item["source"],
                    "task": task,
                }
                if question:
                    changed += 1
                    for name, value in fields.items():
                        setattr(question, name, value)
                    question.reviewed = False
                    question.save()
                else:
                    added += 1
                    question = Question.objects.create(key=item["key"], **fields)
                # keep choice ids stable where possible, past exams refer to them
                existing = list(question.choices.order_by("pk"))
                for i, c in enumerate(item["choices"]):
                    data = {"text": c["text"], "correct": c.get("correct", False),
                            "why": c.get("why", "")}
                    if i < len(existing):
                        question.choices.filter(pk=existing[i].pk).update(**data)
                    else:
                        question.choices.create(**data)
                for stale in existing[len(item["choices"]):]:
                    stale.delete()
            self.stdout.write(f"{folder.name}: {added} added, {changed} updated")

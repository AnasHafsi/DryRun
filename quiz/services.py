"""Question selection and grading."""
import random
from datetime import timedelta

from django.db import transaction
from django.utils import timezone

from .models import Attempt, Exam, Question


def shuffled_choices(question, seed):
    """Stable order for a given seed, so feedback matches what the user saw."""
    choices = sorted(question.choices.all(), key=lambda c: c.pk)
    random.Random(f"{seed}-{question.pk}").shuffle(choices)
    return choices


def is_correct(question, selected):
    return set(selected) == question.correct_ids


def last_results(user, questions):
    """{question id: was the latest attempt correct}"""
    rows = Attempt.objects.filter(user=user, question__in=questions).order_by("pk")
    return {a.question_id: a.correct for a in rows}


def pick_questions(user, questions, count, exclude=()):
    """Missed questions first-class, then unseen, then already known."""
    pool = [q for q in questions if q.pk not in exclude] or list(questions)
    last = last_results(user, pool)
    weights = {False: 6, None: 4, True: 1}
    picked = []
    while pool and len(picked) < count:
        q = random.choices(pool, [weights[last.get(p.pk)] for p in pool])[0]
        pool.remove(q)
        picked.append(q)
    return picked


def active_questions(certification, domain=None):
    qs = Question.objects.filter(domain__certification=certification, active=True)
    if domain:
        qs = qs.filter(domain=domain)
    return qs.prefetch_related("choices")


def exam_quotas(domains, available, total):
    """Split `total` across domains by weight, never exceeding what each has."""
    total = min(total, sum(available.values()))
    quotas = {d.pk: 0 for d in domains}
    for _ in range(total):
        open_domains = [d for d in domains if quotas[d.pk] < available.get(d.pk, 0)]
        # give the next slot to the domain furthest below its weighted share
        best = min(open_domains, key=lambda d: (quotas[d.pk] + 1) / max(d.weight, 1))
        quotas[best.pk] += 1
    return quotas


def start_exam(user, certification):
    domains = list(certification.domains.all())
    by_domain = {d.pk: list(active_questions(certification, d)) for d in domains}
    available = {pk: len(qs) for pk, qs in by_domain.items()}
    quotas = exam_quotas(domains, available, certification.exam_questions)
    ids = [q.pk for pk, n in quotas.items() for q in random.sample(by_domain[pk], n)]
    random.shuffle(ids)
    # keep the real exam's time per question when the bank is still small
    minutes = max(1, round(certification.exam_minutes * len(ids) / certification.exam_questions))
    return Exam.objects.create(
        user=user,
        certification=certification,
        question_ids=ids,
        deadline=timezone.now() + timedelta(minutes=minutes),
    )


@transaction.atomic
def finish_exam(exam):
    exam = Exam.objects.select_for_update().get(pk=exam.pk)
    if exam.finished:
        return exam
    questions = Question.objects.filter(pk__in=exam.question_ids).prefetch_related("choices")
    score = 0
    attempts = []
    for q in questions:
        selected = exam.answers.get(str(q.pk))
        correct = bool(selected) and is_correct(q, selected)
        score += correct
        if selected:
            attempts.append(Attempt(user=exam.user, question=q, correct=correct))
    Attempt.objects.bulk_create(attempts)
    exam.score = score
    exam.finished = timezone.now()
    exam.save()
    return exam

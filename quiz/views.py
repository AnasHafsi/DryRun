import random

from django.conf import settings
from django.contrib.auth.decorators import login_not_required
from django.db.models import Count, Q
from django.http import Http404, HttpResponse, HttpResponseBadRequest, JsonResponse
from django.shortcuts import get_object_or_404, redirect, render
from django.templatetags.static import static
from django.utils.http import urlencode
from django.utils import timezone
from django.views.decorators.http import require_POST

from . import services
from .models import Attempt, Certification, Exam, Question, Task

ROUND_SIZE = 5


def _round_steps(state, current=None, fresh=None):
    """Per-question state of a round, for the tick bar. `fresh` marks the tick just answered."""
    steps = []
    for pk in state["ids"]:
        result = state["results"].get(str(pk))
        step = ("current" if pk == current and result is None
                else "todo" if result is None else "right" if result else "missed")
        steps.append(step + (" fresh" if pk == fresh else ""))
    return steps


def _int(value, default=None):
    try:
        return int(value)
    except (TypeError, ValueError):
        return default


@login_not_required
def manifest(request):
    return JsonResponse(
        {
            "name": settings.APP_NAME,
            "short_name": settings.APP_NAME,
            "start_url": "/",
            "display": "standalone",
            "background_color": "#0d1522",
            "theme_color": "#0d1522",
            "icons": [
                {"src": static(f"quiz/icon-{s}.png"), "sizes": f"{s}x{s}", "type": "image/png"}
                for s in (192, 512)
            ],
        },
        content_type="application/manifest+json",
    )


def home(request):
    certs = Certification.objects.annotate(
        total=Count("domains__questions", filter=Q(domains__questions__active=True))
    ).order_by("name")
    return render(request, "quiz/home.html", {"certs": certs})


def certification(request, slug):
    cert = get_object_or_404(Certification, slug=slug)
    stats = []
    for domain in cert.domains.all():
        questions = list(services.active_questions(cert, domain))
        last = services.last_results(request.user, questions)
        known = sum(last.values())
        missed = sum(1 for ok in last.values() if ok is False)
        cells = ["right"] * known + ["missed"] * missed + ["new"] * (len(questions) - known - missed)
        stats.append(
            {
                "domain": domain,
                "total": len(questions),
                "seen": len(last),
                "known": known,
                "missed": missed,
                "cells": cells,
                "new": len(questions) - known - missed,
                "label": f"{known} right, {missed} missed, {len(questions) - known - missed} not seen yet",
                "percent": round(100 * known / len(questions)) if questions else 0,
            }
        )
    exams = Exam.objects.filter(user=request.user, certification=cert).order_by("-pk")[:5]
    context = {"cert": cert, "stats": stats, "exams": exams, "missed": sum(s["missed"] for s in stats)}
    return render(request, "quiz/certification.html", context)


def coverage(request, slug):
    """Staff only: how many questions each exam guide topic has."""
    if not request.user.is_staff:
        raise Http404
    cert = get_object_or_404(Certification, slug=slug)
    tasks = Task.objects.filter(domain__certification=cert).annotate(
        total=Count("questions", filter=Q(questions__active=True)),
        unreviewed=Count("questions", filter=Q(questions__active=True, questions__reviewed=False)),
    )
    untagged = Question.objects.filter(domain__certification=cert, active=True, task=None).count()
    return render(request, "quiz/coverage.html",
                  {"cert": cert, "tasks": tasks, "untagged": untagged, "bank": sum(t.total for t in tasks)})


def practice(request, slug):
    """One question. ?round=1 gives a short round, ?domain=N filters, ?mistakes=1 only missed ones."""
    cert = get_object_or_404(Certification, slug=slug)
    number = _int(request.GET.get("domain"))
    domain = get_object_or_404(cert.domains, number=number) if number else None
    in_round = request.GET.get("round") == "1"
    mistakes = request.GET.get("mistakes") == "1"
    state_key = f"round-{cert.pk}-{number}-{int(mistakes)}"

    pool = list(services.active_questions(cert, domain))
    if mistakes:
        last = services.last_results(request.user, pool)
        pool = [q for q in pool if last.get(q.pk) is False]

    state = request.session.get(state_key) if in_round else None
    if in_round and (state is None or request.GET.get("new") == "1"):
        picked = services.pick_questions(request.user, pool, ROUND_SIZE)
        state = {"ids": [q.pk for q in picked], "results": {}}
        request.session[state_key] = state

    context = {"cert": cert, "domain": domain, "in_round": in_round, "mistakes": mistakes}
    if in_round:
        pending = [i for i in state["ids"] if str(i) not in state["results"]]
        question = services.active_questions(cert).filter(pk__in=pending[:1]).first()
        context.update(
            position=len(state["results"]) + 1,
            steps=_round_steps(state, question.pk if question else None),
            size=len(state["ids"]),
            right=sum(state["results"].values()),
            done=bool(state["ids"]) and question is None,
        )
    else:
        recent = request.session.get("recent", [])
        picked = services.pick_questions(request.user, pool, 1, exclude=recent)
        question = picked[0] if picked else None

    if question:
        seed = random.randrange(10**9)
        context.update(
            question=question,
            seed=seed,
            choices=services.shuffled_choices(question, seed),
            multi=len(question.correct_ids),
        )
    template = "quiz/_question.html" if request.headers.get("HX-Request") else "quiz/practice.html"
    response = render(request, template, context)
    response["Cache-Control"] = "no-store"
    return response


@require_POST
def answer(request, pk):
    question = get_object_or_404(Question.objects.prefetch_related("choices"), pk=pk, active=True)
    selected = {_int(v) for v in request.POST.getlist("choice")}
    valid = {c.pk for c in question.choices.all()}
    if not selected or not selected <= valid:
        return HttpResponseBadRequest("Choose an answer first.")
    correct = services.is_correct(question, selected)
    Attempt.objects.create(user=request.user, question=question, correct=correct)

    request.session["recent"] = (request.session.get("recent", []) + [question.pk])[-10:]
    cert = question.domain.certification
    domain_number = _int(request.POST.get("domain"))
    in_round = request.POST.get("round") == "1"
    mistakes = request.POST.get("mistakes") == "1"
    state_key = f"round-{cert.pk}-{domain_number}-{int(mistakes)}"
    state = request.session.get(state_key)
    if in_round and state and question.pk in state["ids"]:
        state["results"].setdefault(str(question.pk), correct)
        request.session[state_key] = state

    return render(
        request,
        "quiz/_feedback.html",
        {
            "steps": _round_steps(state, fresh=question.pk) if in_round and state else None,
            "cert": cert,
            "question": question,
            "choices": services.shuffled_choices(question, _int(request.POST.get("seed"), 0)),
            "selected": selected,
            "correct": correct,
            "next_qs": urlencode(
                {k: v for k, v in [("round", in_round and 1), ("domain", domain_number),
                                   ("mistakes", mistakes and 1)] if v}
            ),
        },
    )


@require_POST
def exam_start(request, slug):
    cert = get_object_or_404(Certification, slug=slug)
    running = Exam.objects.filter(
        user=request.user, certification=cert, finished=None, deadline__gt=timezone.now()
    ).first()
    exam = running or services.start_exam(request.user, cert)
    return redirect("exam", pk=exam.pk)


def exam_question(request, pk):
    exam = get_object_or_404(Exam, pk=pk, user=request.user)
    if not exam.finished and (timezone.now() >= exam.deadline or not exam.question_ids):
        exam = services.finish_exam(exam)
    if exam.finished:
        return redirect("exam_result", pk=exam.pk)

    total = len(exam.question_ids)
    n = min(max(_int(request.GET.get("n"), 1), 1), total)
    question = get_object_or_404(
        Question.objects.prefetch_related("choices"), pk=exam.question_ids[n - 1]
    )
    if request.method == "POST":
        valid = {c.pk for c in question.choices.all()}
        selected = [i for i in map(_int, request.POST.getlist("choice")) if i in valid]
        if selected:
            exam.answers[str(question.pk)] = selected
        else:
            exam.answers.pop(str(question.pk), None)
        exam.save(update_fields=["answers"])
        goto = min(max(_int(request.POST.get("goto"), n), 0), total)
        if goto == 0:
            return redirect(f"{request.path}?n={n}#overview")
        return redirect(f"{request.path}?n={goto}")

    return render(
        request,
        "quiz/exam.html",
        {
            "exam": exam,
            "question": question,
            "choices": services.shuffled_choices(question, exam.pk),
            "selected": set(exam.answers.get(str(question.pk), [])),
            "multi": len(question.correct_ids),
            "n": n,
            "total": total,
            "grid": [(i, str(q) in exam.answers) for i, q in enumerate(exam.question_ids, 1)],
            "answered": len(exam.answers),
            "seconds_left": int((exam.deadline - timezone.now()).total_seconds()),
        },
    )


@require_POST
def exam_finish(request, pk):
    exam = get_object_or_404(Exam, pk=pk, user=request.user)
    services.finish_exam(exam)
    return redirect("exam_result", pk=exam.pk)


def exam_result(request, pk):
    exam = get_object_or_404(Exam, pk=pk, user=request.user)
    if not exam.finished:
        return redirect("exam", pk=exam.pk)
    by_id = {
        q.pk: q
        for q in Question.objects.filter(pk__in=exam.question_ids)
        .select_related("domain")
        .prefetch_related("choices")
    }
    rows, domains = [], {}
    for pk_ in exam.question_ids:
        q = by_id.get(pk_)
        if not q:
            continue
        selected = set(exam.answers.get(str(q.pk), []))
        ok = bool(selected) and services.is_correct(q, selected)
        rows.append({"question": q, "ok": ok, "skipped": not selected, "selected": selected,
                     "choices": services.shuffled_choices(q, exam.pk)})
        d = domains.setdefault(q.domain.number, {"domain": q.domain, "right": 0, "total": 0, "cells": []})
        d["right"] += ok
        d["total"] += 1
        d["cells"].append("right" if ok else "missed" if selected else "skipped")
    total = len(exam.question_ids)
    percent = round(100 * exam.score / total) if total else 0
    return render(
        request,
        "quiz/result.html",
        {
            "exam": exam,
            "missed_rows": [r for r in rows if not r["ok"]],
            "right_rows": [r for r in rows if r["ok"]],
            "domains": [domains[k] for k in sorted(domains)],
            "total": total,
            "percent": percent,
            "passed": percent >= exam.certification.pass_percent,
        },
    )


@login_not_required
def healthz(request):
    """Used by the container health check; touches the database so a broken volume shows up."""
    from django.db import connection
    connection.ensure_connection()
    return HttpResponse("ok", content_type="text/plain")

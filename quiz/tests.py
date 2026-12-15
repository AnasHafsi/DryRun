from datetime import timedelta
from io import StringIO

from django.contrib.auth.models import User
from django.core.management import call_command
from django.test import TestCase
from django.urls import reverse
from django.utils import timezone

from . import services
from .models import Attempt, Certification, Exam, Question


class QuizTests(TestCase):
    @classmethod
    def setUpTestData(cls):
        call_command("import_packs", stdout=StringIO())
        cls.cert = Certification.objects.get(slug="aws-clf-c02")
        cls.user = User.objects.create_user("alice", password="x")
        cls.other = User.objects.create_user("bob", password="x")

    def setUp(self):
        self.client.force_login(self.user)

    def answer(self, question, correct=True, **extra):
        ids = question.correct_ids if correct else [
            c.pk for c in question.choices.all() if not c.correct][:1]
        return self.client.post(reverse("answer", args=[question.pk]), {"choice": list(ids), **extra})

    def start_exam(self):
        self.client.post(reverse("exam_start", args=[self.cert.slug]))
        return Exam.objects.get()

    def test_login_required(self):
        self.client.logout()
        for url in ["/", f"/c/{self.cert.slug}/practice/"]:
            self.assertRedirects(self.client.get(url), f"/login/?next={url}")
        self.assertEqual(self.client.get("/manifest.webmanifest").status_code, 200)

    def test_pages_render(self):
        for url in ["/", f"/c/{self.cert.slug}/", f"/c/{self.cert.slug}/practice/",
                    f"/c/{self.cert.slug}/practice/?domain=2"]:
            self.assertEqual(self.client.get(url).status_code, 200, url)

    def test_reimport_keeps_admin_edits(self):
        question = Question.objects.first()
        Question.objects.filter(pk=question.pk).update(text="edited")
        call_command("import_packs", stdout=StringIO())
        question.refresh_from_db()
        self.assertEqual(question.text, "edited")
        choice_ids = list(question.choices.values_list("pk", flat=True))
        call_command("import_packs", "--update", stdout=StringIO())
        question.refresh_from_db()
        self.assertNotEqual(question.text, "edited")
        self.assertEqual(choice_ids, list(question.choices.values_list("pk", flat=True)))

    def test_answer_is_graded_and_saved(self):
        question = Question.objects.first()
        self.assertContains(self.answer(question), "Correct")
        self.assertContains(self.answer(question, correct=False), "Not quite")
        self.assertEqual(list(Attempt.objects.order_by("pk").values_list("correct", flat=True)),
                         [True, False])

    def test_partial_multiple_response_is_wrong(self):
        question = next(q for q in Question.objects.all() if len(q.correct_ids) == 2)
        self.assertFalse(services.is_correct(question, list(question.correct_ids)[:1]))

    def test_empty_or_foreign_choice_rejected(self):
        first, second = Question.objects.all()[:2]
        url = reverse("answer", args=[first.pk])
        self.assertEqual(self.client.post(url, {}).status_code, 400)
        foreign = second.choices.first().pk
        self.assertEqual(self.client.post(url, {"choice": foreign}).status_code, 400)

    def test_quick_round_ends_after_five(self):
        url = f"/c/{self.cert.slug}/practice/?round=1"
        for i in range(5):
            response = self.client.get(url)
            self.assertEqual(response.context["steps"].count("current"), 1)
            self.assertEqual(response.context["steps"].count("right"), i)
            self.answer(response.context["question"], round="1")
        self.assertContains(self.client.get(url), "5 of 5 right")

    def test_exam_quotas_follow_weights(self):
        domains = list(self.cert.domains.all())
        quotas = services.exam_quotas(domains, {d.pk: 100 for d in domains}, 50)
        self.assertEqual([quotas[d.pk] for d in domains], [12, 15, 17, 6])
        short = services.exam_quotas(domains, {d.pk: 2 for d in domains}, 65)
        self.assertEqual(sum(short.values()), 8)

    def test_exam_flow(self):
        exam = self.start_exam()
        url = reverse("exam", args=[exam.pk])
        self.assertEqual(self.client.get(url).status_code, 200)
        question = Question.objects.get(pk=exam.question_ids[0])
        self.client.post(f"{url}?n=1", {"choice": list(question.correct_ids), "goto": "2"})
        self.client.post(reverse("exam_finish", args=[exam.pk]))
        exam.refresh_from_db()
        self.assertEqual(exam.score, 1)
        self.assertContains(self.client.get(reverse("exam_result", args=[exam.pk])), "To review")

    def test_expired_exam_rejects_new_answers(self):
        exam = self.start_exam()
        Exam.objects.update(deadline=timezone.now() - timedelta(seconds=1))
        question = Question.objects.get(pk=exam.question_ids[0])
        self.client.post(reverse("exam", args=[exam.pk]), {"choice": list(question.correct_ids)})
        exam.refresh_from_db()
        self.assertEqual((exam.score, exam.answers), (0, {}))

    def test_users_cannot_see_each_others_exams(self):
        exam = self.start_exam()
        self.client.force_login(self.other)
        for name in ["exam", "exam_result"]:
            self.assertEqual(self.client.get(reverse(name, args=[exam.pk])).status_code, 404)


class LoginRateLimitTests(TestCase):
    def setUp(self):
        User.objects.create_user("alice", password="right-password-1")
        User.objects.create_user("bob", password="right-password-2")

    def login(self, username, password, ip="203.0.113.5"):
        return self.client.post("/login/", {"username": username, "password": password},
                                REMOTE_ADDR=ip, HTTP_X_REAL_IP="198.51.100.9")

    def test_locks_after_five_failures_even_with_right_password(self):
        for _ in range(4):
            self.assertEqual(self.login("alice", "wrong").status_code, 200)
        self.assertEqual(self.login("alice", "wrong").status_code, 429)  # 5th failure locks
        locked = self.login("alice", "right-password-1")
        self.assertEqual(locked.status_code, 429)
        self.assertNotIn("_auth_user_id", self.client.session)

    def test_a_locked_ip_cannot_try_other_usernames(self):
        for _ in range(5):
            self.login("alice", "wrong")
        self.assertEqual(self.login("bob", "right-password-2").status_code, 429)

    def test_other_ips_can_still_log_in_to_other_accounts(self):
        for _ in range(5):
            self.login("alice", "wrong")
        self.assertEqual(self.login("bob", "right-password-2", ip="203.0.113.77").status_code, 302)

    def test_proxy_header_only_trusted_behind_proxy(self):
        from django.test import RequestFactory, override_settings
        from .ratelimit import client_ip
        request = RequestFactory().get("/", REMOTE_ADDR="10.0.0.2", HTTP_X_REAL_IP="198.51.100.9")
        with override_settings(BEHIND_PROXY=False):
            self.assertEqual(client_ip(request), "10.0.0.2")
        with override_settings(BEHIND_PROXY=True):
            self.assertEqual(client_ip(request), "198.51.100.9")

    def test_success_resets_the_counter(self):
        for _ in range(4):
            self.login("alice", "wrong")
        self.assertEqual(self.login("alice", "right-password-1").status_code, 302)
        self.client.logout()
        for _ in range(4):
            self.login("alice", "wrong")
        self.assertEqual(self.login("alice", "right-password-1").status_code, 302)


class PackTests(TestCase):
    """Sanity checks on the question files themselves."""

    def test_pack_is_consistent(self):
        import json
        from pathlib import Path
        folder = Path(__file__).resolve().parent.parent / "packs" / "aws-clf-c02"
        pack = json.loads((folder / "pack.json").read_text())
        items = json.loads((folder / "questions.json").read_text())
        codes = {t["code"] for t in pack["tasks"]}
        keys = [i["key"] for i in items]
        self.assertEqual(len(keys), len(set(keys)), "duplicate question keys")
        self.assertEqual(sum(d["weight"] for d in pack["domains"]), 100)
        for i in items:
            self.assertIn(i["task"], codes, i["key"])
            self.assertEqual(int(i["task"][0]), i["domain"], i["key"])
            self.assertTrue(i["source"].startswith("https://"), i["key"])
            right = sum(c["correct"] for c in i["choices"])
            self.assertTrue(0 < right < len(i["choices"]), i["key"])
            self.assertTrue(len(i["choices"]) >= (5 if right > 1 else 4), i["key"])
            self.assertEqual(len({c["text"] for c in i["choices"]}), len(i["choices"]), i["key"])
        self.assertEqual({i["task"] for i in items}, codes, "a topic has no questions")


class FeatureTests(TestCase):
    @classmethod
    def setUpTestData(cls):
        call_command("import_packs", stdout=StringIO())
        cls.cert = Certification.objects.get(slug="aws-clf-c02")
        cls.user = User.objects.create_user("alice", password="old-password-123")
        cls.staff = User.objects.create_user("admin", password="x", is_staff=True)

    def test_user_can_change_own_password(self):
        self.client.force_login(self.user)
        response = self.client.post("/password/", {
            "old_password": "old-password-123", "new_password1": "a-new-strong-pass-77",
            "new_password2": "a-new-strong-pass-77"})
        self.assertRedirects(response, "/password/done/")
        self.user.refresh_from_db()
        self.assertTrue(self.user.check_password("a-new-strong-pass-77"))

    def test_wrong_old_password_is_rejected(self):
        self.client.force_login(self.user)
        self.client.post("/password/", {"old_password": "nope", "new_password1": "a-new-strong-pass-77",
                                        "new_password2": "a-new-strong-pass-77"})
        self.user.refresh_from_db()
        self.assertTrue(self.user.check_password("old-password-123"))

    def test_coverage_is_staff_only(self):
        url = f"/c/{self.cert.slug}/coverage/"
        self.client.force_login(self.user)
        self.assertEqual(self.client.get(url).status_code, 404)
        self.client.force_login(self.staff)
        self.assertContains(self.client.get(url), "Identify AWS database services")

    def test_import_adds_tasks_to_existing_questions_without_overwriting_edits(self):
        question = Question.objects.get(key="aurora")
        Question.objects.filter(pk=question.pk).update(task=None, text="edited")
        call_command("import_packs", stdout=StringIO())
        question.refresh_from_db()
        self.assertEqual((question.task.code, question.text), ("3.4", "edited"))

    def test_mistakes_mode(self):
        self.client.force_login(self.user)
        url = f"/c/{self.cert.slug}/practice/?mistakes=1"
        self.assertContains(self.client.get(url), "Nothing to fix")
        wrong, right = Question.objects.all()[:2]
        Attempt.objects.create(user=self.user, question=wrong, correct=False)
        Attempt.objects.create(user=self.user, question=right, correct=True)
        for _ in range(10):  # only the missed question is ever offered
            self.assertEqual(self.client.get(url).context["question"], wrong)
        page = self.client.get(f"/c/{self.cert.slug}/")
        self.assertContains(page, "Review my mistakes")
        self.assertContains(page, "1 to fix")
        # answering it correctly removes it from the pile
        self.client.post(reverse("answer", args=[wrong.pk]),
                         {"choice": list(wrong.correct_ids), "mistakes": "1"})
        self.assertContains(self.client.get(url), "Nothing to fix")

    def test_mistakes_round_keeps_the_mode_in_next_link(self):
        self.client.force_login(self.user)
        wrong = Question.objects.first()
        Attempt.objects.create(user=self.user, question=wrong, correct=False)
        self.client.get(f"/c/{self.cert.slug}/practice/?round=1&new=1&mistakes=1")
        response = self.client.post(reverse("answer", args=[wrong.pk]),
                                    {"choice": list(wrong.correct_ids), "round": "1", "mistakes": "1"})
        self.assertContains(response, "round=1")
        self.assertContains(response, "mistakes=1")


class AccessibilityTests(TestCase):
    @classmethod
    def setUpTestData(cls):
        call_command("import_packs", stdout=StringIO())
        cls.user = User.objects.create_user("alice", password="x")

    def setUp(self):
        self.client.force_login(self.user)

    def test_choices_are_named_by_the_question(self):
        page = self.client.get("/c/aws-clf-c02/practice/?round=1&new=1").content.decode()
        self.assertRegex(page, r'role="(radiogroup|group)" aria-labelledby="q-\d+"')
        self.assertRegex(page, r'id="q-\d+"')
        self.assertIn("data-focus", page)
        self.assertIn("Question 1 of 5", page)

    def test_feedback_heading_receives_focus(self):
        q = Question.objects.first()
        page = self.client.post(reverse("answer", args=[q.pk]), {"choice": list(q.correct_ids)}).content.decode()
        self.assertRegex(page, r'<h1 class="verdict[^"]*" tabindex="-1" data-focus>Correct</h1>')

    def test_check_button_starts_disabled_and_empty_post_explains(self):
        page = self.client.get("/c/aws-clf-c02/practice/").content.decode()
        self.assertIn("disabled data-needs-choice", page)
        q = Question.objects.first()
        response = self.client.post(reverse("answer", args=[q.pk]), {})
        self.assertEqual((response.status_code, response.content), (400, b"Choose an answer first."))


class MotionMarkupTests(TestCase):
    @classmethod
    def setUpTestData(cls):
        call_command("import_packs", stdout=StringIO())
        cls.user = User.objects.create_user("alice", password="x")

    def setUp(self):
        self.client.force_login(self.user)

    def test_answered_tick_is_marked_fresh_once(self):
        response = self.client.get("/c/aws-clf-c02/practice/?round=1&new=1")
        q = response.context["question"]
        self.assertContains(response, "swap-in")
        page = self.client.post(reverse("answer", args=[q.pk]), {"choice": list(q.correct_ids), "round": "1"})
        self.assertEqual(sum("fresh" in step for step in page.context["steps"]), 1)
        self.assertContains(page, 'class="right fresh"')
        nxt = self.client.get("/c/aws-clf-c02/practice/?round=1")
        self.assertEqual(sum("fresh" in step for step in nxt.context["steps"]), 0)


class SelfHostTests(TestCase):
    def test_healthz_is_public(self):
        response = self.client.get("/healthz")
        self.assertEqual(response.status_code, 200)

    def test_bootstrap_creates_admin_once(self):
        from io import StringIO
        from django.core.management import call_command
        from django.contrib.auth import get_user_model
        User = get_user_model()
        out = StringIO()
        with self.settings():
            call_command("bootstrap", stdout=out)
        self.assertEqual(User.objects.filter(is_superuser=True).count(), 1)
        self.assertIn("Password:", out.getvalue())
        out2 = StringIO(); call_command("bootstrap", stdout=out2)
        self.assertEqual(User.objects.count(), 1)
        self.assertEqual(out2.getvalue(), "")


class ReviewFlagTests(TestCase):
    def setUp(self):
        from django.contrib.auth import get_user_model
        from quiz.models import Certification, Domain, Question, Choice
        self.user = get_user_model().objects.create_user("flagger", password="pw-flag-test-1")
        cert = Certification.objects.create(slug="t", name="T", code="T1", exam_questions=5, exam_minutes=10, pass_percent=70)
        dom = Domain.objects.create(certification=cert, number=1, name="D", weight=100)
        self.q = Question.objects.create(domain=dom, key="k", text="Which one?", explanation="Because.", source_url="https://example.com", reviewed=False)
        Choice.objects.create(question=self.q, text="Right", correct=True)
        Choice.objects.create(question=self.q, text="Wrong", correct=False)
        self.client.force_login(self.user)

    def test_flag_shows_until_reviewed(self):
        page = self.client.get("/c/t/practice/")
        self.assertContains(page, "Not reviewed yet")
        self.q.reviewed = True; self.q.save()
        page = self.client.get("/c/t/practice/")
        self.assertNotContains(page, "Not reviewed yet")

from django.conf import settings
from django.db import models


class Certification(models.Model):
    slug = models.SlugField(unique=True)
    name = models.CharField(max_length=200)
    code = models.CharField(max_length=30)
    exam_questions = models.PositiveIntegerField()
    exam_minutes = models.PositiveIntegerField()
    pass_percent = models.PositiveIntegerField(help_text="Approximate target for mock exams")

    def __str__(self):
        return f"{self.name} ({self.code})"


class Domain(models.Model):
    certification = models.ForeignKey(Certification, models.CASCADE, related_name="domains")
    number = models.PositiveIntegerField()
    name = models.CharField(max_length=200)
    weight = models.PositiveIntegerField(help_text="Percent of the scored exam")

    class Meta:
        ordering = ["number"]
        constraints = [models.UniqueConstraint(fields=["certification", "number"], name="uniq_domain")]

    def __str__(self):
        return f"{self.certification.code} {self.number}. {self.name}"


class Task(models.Model):
    """An exam guide task statement, e.g. 3.4 Identify AWS database services."""

    domain = models.ForeignKey(Domain, models.CASCADE, related_name="tasks")
    code = models.CharField(max_length=10)
    title = models.CharField(max_length=300)

    class Meta:
        ordering = ["domain__number", "code"]
        constraints = [models.UniqueConstraint(fields=["domain", "code"], name="uniq_task")]

    def __str__(self):
        return f"{self.code} {self.title}"


class Question(models.Model):
    domain = models.ForeignKey(Domain, models.CASCADE, related_name="questions")
    task = models.ForeignKey(Task, models.SET_NULL, null=True, blank=True, related_name="questions")
    key = models.SlugField(max_length=80, unique=True)
    text = models.TextField()
    explanation = models.TextField()
    source_url = models.URLField(max_length=500)
    reviewed = models.BooleanField(default=False)
    active = models.BooleanField(default=True)

    def __str__(self):
        return self.text[:80]

    @property
    def correct_ids(self):
        return {c.pk for c in self.choices.all() if c.correct}


class Choice(models.Model):
    question = models.ForeignKey(Question, models.CASCADE, related_name="choices")
    text = models.CharField(max_length=500)
    correct = models.BooleanField(default=False)
    why = models.TextField(blank=True, help_text="Why this choice is right or wrong")

    def __str__(self):
        return self.text


class Attempt(models.Model):
    user = models.ForeignKey(settings.AUTH_USER_MODEL, models.CASCADE)
    question = models.ForeignKey(Question, models.CASCADE)
    correct = models.BooleanField()
    created = models.DateTimeField(auto_now_add=True)


class Exam(models.Model):
    user = models.ForeignKey(settings.AUTH_USER_MODEL, models.CASCADE)
    certification = models.ForeignKey(Certification, models.CASCADE)
    question_ids = models.JSONField()
    answers = models.JSONField(default=dict)  # {question id: [choice ids]}
    started = models.DateTimeField(auto_now_add=True)
    deadline = models.DateTimeField()
    finished = models.DateTimeField(null=True, blank=True)
    score = models.PositiveIntegerField(null=True, blank=True)  # correct answers

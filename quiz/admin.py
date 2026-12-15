from django.contrib import admin
from django.core.exceptions import ValidationError
from django.forms.models import BaseInlineFormSet

from .models import Certification, Choice, Domain, Question, Task


class ChoiceFormSet(BaseInlineFormSet):
    def clean(self):
        super().clean()
        kept = [f.cleaned_data for f in self.forms
                if f.cleaned_data and not f.cleaned_data.get("DELETE")]
        right = sum(bool(d.get("correct")) for d in kept)
        if not 0 < right < len(kept):
            raise ValidationError("Mark at least one choice correct and leave at least one wrong.")


class ChoiceInline(admin.TabularInline):
    model = Choice
    formset = ChoiceFormSet
    extra = 0


@admin.register(Question)
class QuestionAdmin(admin.ModelAdmin):
    list_display = ["__str__", "task", "reviewed", "active"]
    list_filter = ["reviewed", "active", "domain", "task"]
    search_fields = ["text", "key"]
    inlines = [ChoiceInline]
    actions = ["mark_reviewed"]

    @admin.action(description="Mark as reviewed")
    def mark_reviewed(self, request, queryset):
        queryset.update(reviewed=True)


class DomainInline(admin.TabularInline):
    model = Domain
    extra = 0


@admin.register(Certification)
class CertificationAdmin(admin.ModelAdmin):
    list_display = ["name", "code"]
    inlines = [DomainInline]

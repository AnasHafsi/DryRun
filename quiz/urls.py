from django.contrib.auth import views as auth_views
from django.urls import path, reverse_lazy

from . import views

urlpatterns = [
    path("", views.home, name="home"),
    path("healthz", views.healthz, name="healthz"),
    path("manifest.webmanifest", views.manifest, name="manifest"),
    path("c/<slug:slug>/", views.certification, name="certification"),
    path("c/<slug:slug>/coverage/", views.coverage, name="coverage"),
    path("c/<slug:slug>/practice/", views.practice, name="practice"),
    path("c/<slug:slug>/exam/", views.exam_start, name="exam_start"),
    path("q/<int:pk>/answer/", views.answer, name="answer"),
    path("exam/<int:pk>/", views.exam_question, name="exam"),
    path("exam/<int:pk>/finish/", views.exam_finish, name="exam_finish"),
    path("exam/<int:pk>/result/", views.exam_result, name="exam_result"),
    path("password/", auth_views.PasswordChangeView.as_view(
        success_url=reverse_lazy("password_change_done")), name="password_change"),
    path("password/done/", auth_views.PasswordChangeDoneView.as_view(), name="password_change_done"),
]

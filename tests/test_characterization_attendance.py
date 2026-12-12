"""Characterization: POST /attendance matrix over HTTP.

Covers success (present/late), duplicate, device_used, not_eligible,
ambiguous, student_not_found, rate_limited, closed, not_open, bad CSRF,
no-event, and the PIN/event-code-never-verified divergence.
"""
from sqlalchemy import func, select

from app.models import Attendance, AuditLog, FailedAttempt
from tests.conftest import public_csrf
from tests.seed_copy import scalar, seed_session

GABRIEL = {"first_name": "Gabriel", "last_name": "Wong", "section": "1-1"}
ANA = {"first_name": "Ana", "last_name": "Cruz", "section": "1-1"}
BEN_NOT_ELIGIBLE = {"first_name": "Ben", "last_name": "Torres", "section": "1-2"}


def _post(client, identity, csrf=None, **extra):
    data = {**identity, "csrf": csrf if csrf is not None else public_csrf(client), **extra}
    return client.post("/attendance", data=data, follow_redirects=False)


def _audit_actions(db_path):
    db = seed_session(db_path)
    try:
        return [(row.action, row.result) for row in db.scalars(select(AuditLog).order_by(AuditLog.id)).all()]
    finally:
        db.close()


def test_success_present(http_client, seed_db_path):
    response = _post(http_client, GABRIEL)
    assert response.status_code == 200
    assert "Attendance recorded" in response.text
    attendance = scalar(seed_db_path, select(Attendance).where(Attendance.student_id == 1))
    assert attendance.status == "present"
    assert attendance.method == "automatic"
    assert ("attendance_submitted", "success") in _audit_actions(seed_db_path)


def test_success_late_after_late_after(client_factory):
    client, db_path = client_factory(event_window="late")
    response = _post(client, GABRIEL)
    assert response.status_code == 200
    assert scalar(db_path, select(Attendance).where(Attendance.student_id == 1)).status == "late"


def test_pin_and_event_code_fields_are_ignored_divergence(http_client, seed_db_path):
    # D1/D2: Python stores PINs/event codes but the form/service never
    # verify them. Bogus pin/code fields do not affect the outcome.
    response = _post(http_client, GABRIEL, pin="000000", event_code="000000")
    assert response.status_code == 200
    assert "Attendance recorded" in response.text


def test_duplicate_from_fresh_session(http_client, seed_db_path):
    assert _post(http_client, GABRIEL).status_code == 200
    http_client.cookies.clear()
    response = _post(http_client, GABRIEL)
    assert response.status_code == 400
    assert "Attendance is already recorded for this student." in response.text
    assert scalar(seed_db_path, select(func.count()).select_from(Attendance)) == 1
    assert ("duplicate_attendance_attempt", "rejected") in _audit_actions(seed_db_path)


def test_device_used_second_student_same_session(http_client, seed_db_path):
    assert _post(http_client, GABRIEL).status_code == 200
    response = _post(http_client, ANA)
    assert response.status_code == 400
    assert "Attendance was already submitted from this device for this event." in response.text
    assert scalar(seed_db_path, select(func.count()).select_from(Attendance)) == 1
    assert ("device_reuse_attempt", "rejected") in _audit_actions(seed_db_path)


def test_not_eligible_student(http_client, seed_db_path):
    response = _post(http_client, BEN_NOT_ELIGIBLE)
    assert response.status_code == 400
    assert "This student is not eligible for this event." in response.text
    assert ("attendance_submission", "not_eligible") in _audit_actions(seed_db_path)


def test_ambiguous_student_records_failure(client_factory):
    client, db_path = client_factory(event_window="open", ambiguous_pair=True)
    response = _post(client, {"first_name": "Sam", "last_name": "Lee", "section": "1-3"})
    assert response.status_code == 400
    assert "More than one student matches. Please ask attendance staff for help." in response.text
    assert scalar(db_path, select(func.count()).select_from(FailedAttempt)) == 1
    assert ("attendance_invalid_attempt", "rejected") in _audit_actions(db_path)


def test_student_not_found_records_failure(http_client, seed_db_path):
    response = _post(http_client, {"first_name": "Nobody", "last_name": "Here", "section": "1-1"})
    assert response.status_code == 400
    import html as _html
    assert "We couldn't find a matching student. Check the spelling and section." in _html.unescape(response.text)
    assert scalar(seed_db_path, select(func.count()).select_from(FailedAttempt)) == 1


def test_rate_limited_after_five_failures(http_client, seed_db_path):
    nobody = {"first_name": "Nobody", "last_name": "Here", "section": "1-1"}
    for _ in range(5):
        assert _post(http_client, nobody).status_code == 400
    response = _post(http_client, nobody)
    assert response.status_code == 429
    assert response.headers.get("retry-after") == "600"
    assert "Too many incorrect attempts. Wait 10 minutes and try again." in response.text
    assert ("rate_limit_triggered", "rejected") in _audit_actions(seed_db_path)


def test_closed_window_rejected(client_factory):
    client, _ = client_factory(event_window="closed")
    # GET / on a closed-window event renders locked and issues no usable
    # form, but the session/CSRF cookies are still set by the route, and
    # submit_attendance re-checks the window server-side.
    csrf = client.get("/").cookies.get("attendance_csrf")
    response = client.post("/attendance", data={**GABRIEL, "csrf": csrf}, follow_redirects=False)
    assert response.status_code == 400
    assert "Attendance is already closed." in response.text
    assert 'action="/attendance"' not in response.text  # locked render


def test_not_open_yet_rejected(client_factory):
    client, _ = client_factory(event_window="upcoming")
    csrf = client.get("/").cookies.get("attendance_csrf")
    response = client.post("/attendance", data={**GABRIEL, "csrf": csrf}, follow_redirects=False)
    assert response.status_code == 400
    assert "Attendance is not open yet." in response.text


def test_bad_csrf_rejected(http_client):
    public_csrf(http_client)
    response = _post(http_client, GABRIEL, csrf="bogus-token")
    assert response.status_code == 400
    assert "This form expired. Refresh the page and try again." in response.text


def test_no_event_today_conflict(client_factory):
    client, _ = client_factory(event_window=None)
    response = client.post("/attendance", data={**GABRIEL, "csrf": "anything"},
                           follow_redirects=False)
    assert response.status_code == 409
    assert "No attendance event is scheduled today." in response.text

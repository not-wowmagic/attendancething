"""Characterization: public form states on GET / (no event / upcoming /
open / closed-window / device-locked / already-used / override)."""
from sqlalchemy import select

from app.models import Attendance, AttendanceSession
from tests.conftest import login_admin
from tests.seed_copy import seed_session


def _submit_gabriel(client):
    csrf = client.get("/").cookies.get("attendance_csrf")
    return client.post("/attendance", data={
        "first_name": "Gabriel", "last_name": "Wong", "section": "1-1", "csrf": csrf,
    }, follow_redirects=False)


def test_no_event_today_message_and_no_form(client_factory):
    client, _ = client_factory(event_window=None)
    response = client.get("/")
    assert response.status_code == 200
    assert "No attendance event is scheduled today." in response.text
    assert 'action="/attendance"' not in response.text


def test_upcoming_event_is_locked_with_not_open_message(client_factory):
    client, _ = client_factory(event_window="upcoming")
    response = client.get("/")
    assert response.status_code == 200
    assert "Attendance is not open yet." in response.text
    assert 'action="/attendance"' not in response.text


def test_closed_window_event_is_locked_with_closed_message(client_factory):
    # Python's current_event still selects today's active event after its
    # window closes, so the form renders locked instead of "no event".
    client, _ = client_factory(event_window="closed")
    response = client.get("/")
    assert response.status_code == 200
    assert "Attendance is already closed." in response.text
    assert 'action="/attendance"' not in response.text


def test_open_event_shows_unlocked_form_with_hardcoded_sections(http_client):
    response = http_client.get("/")
    assert response.status_code == 200
    assert "Seed Event" in response.text
    assert 'action="/attendance"' in response.text
    assert 'name="csrf"' in response.text
    # Characterizes the hardcoded 1-1..1-15 section dropdown.
    for section in ("1-1", "1-7", "1-15"):
        assert f'value="{section}"' in response.text
    assert http_client.cookies.get("attendance_session")
    assert http_client.cookies.get("attendance_csrf")


def test_used_session_revisit_shows_prior_result(http_client):
    submitted = _submit_gabriel(http_client)
    assert submitted.status_code == 200
    assert "Attendance recorded" in submitted.text
    revisit = http_client.get("/")
    assert revisit.status_code == 200
    assert "Attendance recorded" in revisit.text
    assert "Gabriel M Wong" in revisit.text  # stored middle name is included
    assert 'action="/attendance"' not in revisit.text


def test_used_session_without_attendance_shows_device_locked(http_client, seed_db_path):
    submitted = _submit_gabriel(http_client)
    assert submitted.status_code == 200
    # Unlink the attendance so the used session has no result to render.
    db = seed_session(seed_db_path)
    try:
        attendance = db.scalar(select(Attendance))
        attendance.session_id = None
        db.commit()
    finally:
        db.close()
    response = http_client.get("/")
    assert response.status_code == 200
    assert "This device has already been used for this event." in response.text
    assert 'action="/attendance"' not in response.text


def test_override_allowed_session_sees_staff_message(http_client, seed_db_path):
    assert _submit_gabriel(http_client).status_code == 200
    db = seed_session(seed_db_path)
    try:
        used = db.scalar(select(AttendanceSession).where(AttendanceSession.used.is_(True)))
        session_id = used.id
    finally:
        db.close()
    csrf = login_admin(http_client, "eventadmin")
    override = http_client.post(f"/admin/sessions/{session_id}/override",
                                data={"csrf": csrf, "reason": "verified shared device"},
                                follow_redirects=False)
    assert override.status_code == 303
    response = http_client.get("/")
    assert response.status_code == 200
    assert "A staff member approved one additional submission from this device." in response.text
    assert 'action="/attendance"' in response.text

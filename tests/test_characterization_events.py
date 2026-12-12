"""Characterization: events create/assign-all/rotate-code/close +
time-order and event-code validation."""
import json

from sqlalchemy import func, select

from app.models import AuditLog, Event, EventCode, EventParticipant, Student
from app.security import digest, hash_password
from tests.conftest import login_admin
from tests.seed_copy import scalar, seed_session

BASE = {
    "name": "Characterization Event", "venue": "Hall",
    "event_date": "2027-01-10",
    "attendance_open": "2027-01-10T08:00", "event_start": "2027-01-10T09:00",
    "late_after": "2027-01-10T09:15", "attendance_close": "2027-01-10T12:00",
    "event_code": "135790",
}


def _admin(client, username="eventadmin"):
    return login_admin(client, username)


def _create(client, csrf, **overrides):
    data = {**BASE, **overrides, "csrf": csrf}
    return client.post("/admin/events", data=data, follow_redirects=False)


def _event_named(db_path, name):
    db = seed_session(db_path)
    try:
        return db.scalar(select(Event).where(Event.name == name))
    finally:
        db.close()


def _audit(db_path, action):
    db = seed_session(db_path)
    try:
        return db.scalars(select(AuditLog).where(AuditLog.action == action)
                          .order_by(AuditLog.id)).all()
    finally:
        db.close()


def test_create_event_success_hashes_code_and_audits(http_client, seed_db_path):
    csrf = _admin(http_client)
    response = _create(http_client, csrf)
    assert response.status_code == 303
    assert response.headers["location"] == "/admin/events"
    event = _event_named(seed_db_path, "Characterization Event")
    assert event is not None and event.status == "active"
    assert event.venue == "Hall"
    code = scalar(seed_db_path, select(EventCode).where(EventCode.event_id == event.id))
    assert code.code_hash == digest("135790") and code.code_hash != "135790"
    assert code.enabled is True
    rows = _audit(seed_db_path, "event_created")
    assert len(rows) == 1 and rows[0].result == "success"
    assert json.loads(rows[0].metadata_json) == {"assigned_all": False}
    assert "Characterization Event" in http_client.get("/admin/events").text


def test_create_with_assign_all_assigns_only_active_students(http_client, seed_db_path):
    db = seed_session(seed_db_path)
    try:
        db.add(Student(student_number="2026000099", first_name="Ina", last_name="Ctive",
                       program="BSIT", year_level="1", section="1-1", status="inactive",
                       attendance_pin_hash=hash_password("000000")))
        db.commit()
    finally:
        db.close()
    csrf = _admin(http_client)
    assert _create(http_client, csrf, assign_all="true").status_code == 303
    event = _event_named(seed_db_path, "Characterization Event")
    count = scalar(seed_db_path, select(func.count()).select_from(EventParticipant)
                   .where(EventParticipant.event_id == event.id))
    assert count == 3  # the 3 active seed students; inactive student excluded
    rows = _audit(seed_db_path, "event_created")
    assert json.loads(rows[0].metadata_json) == {"assigned_all": True}


def test_create_equal_boundary_times_allowed(http_client):
    csrf = _admin(http_client)
    response = _create(http_client, csrf, event_start="2027-01-10T08:00",
                       late_after="2027-01-10T08:00", attendance_close="2027-01-10T08:00")
    assert response.status_code == 303  # <= chain: equal boundaries pass


def test_create_time_order_violation_400(http_client, seed_db_path):
    csrf = _admin(http_client)
    response = _create(http_client, csrf, event_start="2027-01-10T07:00")  # before open
    assert response.status_code == 400
    assert "Event times must be in opening, start, late, closing order" in response.text
    assert _event_named(seed_db_path, "Characterization Event") is None


def test_create_bad_event_codes_400(http_client, seed_db_path):
    csrf = _admin(http_client)
    for code in ("12345", "12345a", ""):
        response = _create(http_client, csrf, event_code=code)
        assert response.status_code == 400, code
        assert "Event code must be at least 6 digits" in response.text
    assert _event_named(seed_db_path, "Characterization Event") is None


def test_create_requires_event_admin_and_csrf(http_client):
    staff_csrf = login_admin(http_client, "staff")
    denied = _create(http_client, staff_csrf)
    assert denied.status_code == 303  # role denial redirects to login
    assert denied.headers["location"] == "/admin/login"

    csrf = _admin(http_client)
    bad = _create(http_client, "bogus")
    assert bad.status_code == 403
    assert "Invalid CSRF token" in bad.text


def test_assign_all_adds_missing_and_is_idempotent(http_client, seed_db_path):
    csrf = _admin(http_client)
    assert scalar(seed_db_path, select(func.count()).select_from(EventParticipant)
                  .where(EventParticipant.event_id == 1)) == 2
    for _ in range(2):
        response = http_client.post("/admin/events/1/assign-all",
                                    data={"csrf": csrf}, follow_redirects=False)
        assert response.status_code == 303
    assert scalar(seed_db_path, select(func.count()).select_from(EventParticipant)
                  .where(EventParticipant.event_id == 1)) == 3
    rows = _audit(seed_db_path, "event_participants_assigned")
    assert len(rows) == 2 and all(r.result == "success" for r in rows)


def test_rotate_code_disables_old_and_adds_new(http_client, seed_db_path):
    csrf = _admin(http_client)
    response = http_client.post("/admin/events/1/rotate-code",
                                data={"csrf": csrf, "event_code": "654321"},
                                follow_redirects=False)
    assert response.status_code == 303
    db = seed_session(seed_db_path)
    try:
        codes = db.scalars(select(EventCode).order_by(EventCode.id)).all()
        assert codes[0].enabled is False and codes[0].code_hash == digest("741926")
        assert codes[1].enabled is True and codes[1].code_hash == digest("654321")
    finally:
        db.close()
    assert [r.result for r in _audit(seed_db_path, "event_code_changed")] == ["success"]


def test_rotate_code_validation_and_closed_event_404(http_client):
    csrf = _admin(http_client)
    bad = http_client.post("/admin/events/1/rotate-code",
                           data={"csrf": csrf, "event_code": "123"}, follow_redirects=False)
    assert bad.status_code == 400
    assert http_client.post("/admin/events/1/close", data={"csrf": csrf},
                            follow_redirects=False).status_code == 303
    closed = http_client.post("/admin/events/1/rotate-code",
                              data={"csrf": csrf, "event_code": "654321"}, follow_redirects=False)
    assert closed.status_code == 404
    assert "Active event not found" in closed.text


def test_close_event_disables_codes_and_audits(http_client, seed_db_path):
    csrf = _admin(http_client)
    assert http_client.post("/admin/events/1/close", data={"csrf": csrf},
                            follow_redirects=False).status_code == 303
    event = scalar(seed_db_path, select(Event).where(Event.id == 1))
    assert event.status == "closed"
    assert scalar(seed_db_path, select(func.count()).select_from(EventCode)
                  .where(EventCode.enabled.is_(True))) == 0
    assert [r.result for r in _audit(seed_db_path, "event_closed")] == ["success"]


def test_close_missing_event_404(http_client):
    csrf = _admin(http_client)
    response = http_client.post("/admin/events/9999/close", data={"csrf": csrf},
                                follow_redirects=False)
    assert response.status_code == 404
    assert "Event not found" in response.text

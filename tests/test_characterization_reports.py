"""Characterization: CSV+PDF report content, audit rows per action, and
the remaining admin routes (sessions override, users, backup, audit page).
"""
import csv
import io
import json
import shutil

from sqlalchemy import select

from app.models import (
    AdminUser, AttendanceSession, AuditLog, BackupRecord, Event,
)
from app.security import digest
from tests.conftest import login_admin
from tests.seed_copy import scalar, seed_session


def _audit(db_path):
    db = seed_session(db_path)
    try:
        return db.scalars(select(AuditLog).order_by(AuditLog.id)).all()
    finally:
        db.close()


def _actions(db_path):
    return [(r.action, r.result) for r in _audit(db_path)]


# -- CSV report -------------------------------------------------------------------

def test_csv_report_content_and_audit(client_factory):
    client, db_path = client_factory(with_used_session=True)
    login_admin(client, "viewer")  # viewer role may export (Python parity)
    response = client.get("/admin/events/1/report.csv")
    assert response.status_code == 200
    assert response.headers["content-type"].startswith("text/csv")
    assert 'filename="event-1-attendance.csv"' in response.headers["content-disposition"]
    rows = list(csv.reader(io.StringIO(response.text)))
    assert rows[0] == ["Student Number", "Name", "Program", "Year Level",
                       "Section", "Time In", "Status", "Method"]
    by_number = {r[0]: r for r in rows[1:]}
    assert set(by_number) == {"2026000001", "2026000002"}
    ana = by_number["2026000002"]
    assert ana[1] == "Ana Cruz" and ana[6] == "Present" and ana[7] == "Automatic"
    assert ana[5]  # time-in rendered
    gabriel = by_number["2026000001"]
    assert gabriel[6] == "Absent" and gabriel[7] == "" and gabriel[5] == ""
    # PINs/hashes never exported.
    for secret in ("582193", "129384", "$argon2id$"):
        assert secret not in response.text
    exports = [r for r in _audit(db_path) if r.action == "report_exported"]
    assert len(exports) == 1 and json.loads(exports[0].metadata_json) == {"format": "csv"}


def test_csv_report_unknown_event_is_header_only_200(http_client):
    # Divergence: csv_report never checks the event exists (pdf_report does).
    login_admin(http_client, "admin")
    response = http_client.get("/admin/events/9999/report.csv")
    assert response.status_code == 200
    assert list(csv.reader(io.StringIO(response.text))) == [
        ["Student Number", "Name", "Program", "Year Level", "Section", "Time In", "Status", "Method"]]


# -- PDF report ---------------------------------------------------------------------

def test_pdf_report_magic_and_audit(http_client, seed_db_path):
    login_admin(http_client, "admin")
    response = http_client.get("/admin/events/1/report.pdf")
    assert response.status_code == 200
    assert response.headers["content-type"] == "application/pdf"
    assert 'filename="event-1-attendance.pdf"' in response.headers["content-disposition"]
    assert response.content.startswith(b"%PDF")
    assert len(response.content) > 1000
    exports = [r for r in _audit(seed_db_path) if r.action == "report_exported"]
    assert len(exports) == 1 and json.loads(exports[0].metadata_json) == {"format": "pdf"}


def test_pdf_report_unknown_event_404(http_client):
    login_admin(http_client, "admin")
    response = http_client.get("/admin/events/9999/report.pdf")
    assert response.status_code == 404


# -- sessions + override --------------------------------------------------------------

def test_sessions_page_lists_used_and_empty_state(client_factory):
    client, _ = client_factory(with_used_session=True)
    login_admin(client, "eventadmin")
    page = client.get("/admin/sessions")
    assert "Ana Cruz" in page.text and "Seed Event" in page.text

    empty_client, _ = client_factory()
    login_admin(empty_client, "eventadmin")
    assert "No used device sessions." in empty_client.get("/admin/sessions").text


def _used_session_id(db_path):
    db = seed_session(db_path)
    try:
        return db.scalar(select(AttendanceSession.id).where(AttendanceSession.used.is_(True)))
    finally:
        db.close()


def test_override_validation_errors(client_factory):
    client, db_path = client_factory(with_used_session=True)
    csrf = login_admin(client, "eventadmin")
    session_id = _used_session_id(db_path)
    short = client.post(f"/admin/sessions/{session_id}/override",
                        data={"csrf": csrf, "reason": "short"}, follow_redirects=False)
    assert short.status_code == 400
    assert "A specific override reason is required" in short.text
    missing = client.post("/admin/sessions/9999/override",
                          data={"csrf": csrf, "reason": "verified shared device"},
                          follow_redirects=False)
    assert missing.status_code == 404
    assert "Used attendance session not found" in missing.text


def test_override_unused_session_404_and_audit(client_factory):
    client, db_path = client_factory(with_used_session=True)
    db = seed_session(db_path)
    try:
        event_id = db.scalar(select(Event.id))
        db.add(AttendanceSession(event_id=event_id, session_token_hash=digest("unused-tok"),
                                 csrf_token_hash=digest("unused-csrf"), used=False))
        db.commit()
        unused_id = db.scalar(select(AttendanceSession.id).where(AttendanceSession.used.is_(False)))
    finally:
        db.close()
    csrf = login_admin(client, "eventadmin")
    response = client.post(f"/admin/sessions/{unused_id}/override",
                           data={"csrf": csrf, "reason": "verified shared device"},
                           follow_redirects=False)
    assert response.status_code == 404

    used_id = _used_session_id(db_path)
    ok = client.post(f"/admin/sessions/{used_id}/override",
                     data={"csrf": csrf, "reason": "verified shared device"},
                     follow_redirects=False)
    assert ok.status_code == 303
    db = seed_session(db_path)
    try:
        assert db.get(AttendanceSession, used_id).override_allowed is True
    finally:
        db.close()
    rows = [r for r in _audit(db_path) if r.action == "device_session_override"]
    assert len(rows) == 1 and rows[0].result == "success"
    assert json.loads(rows[0].metadata_json) == {"reason": "verified shared device"}


def test_override_denied_to_staff(client_factory):
    client, db_path = client_factory(with_used_session=True)
    csrf = login_admin(client, "staff")
    response = client.post(f"/admin/sessions/{_used_session_id(db_path)}/override",
                           data={"csrf": csrf, "reason": "verified shared device"},
                           follow_redirects=False)
    assert response.status_code == 303  # role denial redirects to login


# -- users ----------------------------------------------------------------------------

def test_create_user_success_and_audit(http_client, seed_db_path):
    csrf = login_admin(http_client, "admin")
    response = http_client.post("/admin/users", data={
        "csrf": csrf, "username": "newhire", "full_name": "New Hire",
        "role": "viewer", "password": "newhire-test-password",
    }, follow_redirects=False)
    assert response.status_code == 303
    assert response.headers["location"] == "/admin/users"
    created = scalar(seed_db_path, select(AdminUser).where(AdminUser.username == "newhire"))
    assert created.role == "viewer" and created.active is True
    rows = [r for r in _audit(seed_db_path) if r.action == "admin_user_created"]
    assert len(rows) == 1
    assert json.loads(rows[0].metadata_json) == {"created_user_id": created.id, "role": "viewer"}
    assert "New Hire" in http_client.get("/admin/users").text


def test_create_user_validation(http_client):
    csrf = login_admin(http_client, "admin")
    base = {"csrf": csrf, "username": "another", "full_name": "Another",
            "role": "viewer", "password": "another-test-password"}
    bad_role = http_client.post("/admin/users", data={**base, "role": "boss"},
                                follow_redirects=False)
    assert bad_role.status_code == 400 and "Invalid role" in bad_role.text
    short_pw = http_client.post("/admin/users", data={**base, "password": "short"},
                                follow_redirects=False)
    assert short_pw.status_code == 400
    assert "Admin passwords must contain at least 12 characters" in short_pw.text
    duplicate = http_client.post("/admin/users", data={**base, "username": "admin"},
                                 follow_redirects=False)
    assert duplicate.status_code == 409 and "Username already exists" in duplicate.text


def test_create_user_denied_to_event_admin(http_client):
    csrf = login_admin(http_client, "eventadmin")
    response = http_client.post("/admin/users", data={
        "csrf": csrf, "username": "sneaky", "full_name": "Sneaky",
        "role": "viewer", "password": "sneaky-test-password",
    }, follow_redirects=False)
    assert response.status_code == 303


# -- backup ------------------------------------------------------------------------------

def test_backup_route_creates_record_and_file(client_factory, tmp_path, monkeypatch):
    import app.backup_service as backup_service

    client, db_path = client_factory()
    fake_root = tmp_path / "approot"
    (fake_root / "data").mkdir(parents=True)
    shutil.copyfile(db_path, fake_root / "data" / "attendance.db")
    monkeypatch.setattr(backup_service, "ROOT", fake_root)

    csrf = login_admin(client, "eventadmin")
    response = client.post("/admin/backup", data={"csrf": csrf}, follow_redirects=False)
    assert response.status_code == 303 and response.headers["location"] == "/admin"
    db = seed_session(db_path)
    try:
        records = db.scalars(select(BackupRecord).order_by(BackupRecord.id)).all()
    finally:
        db.close()
    assert len(records) == 2  # seed row + the one this route created
    record = records[-1]
    assert record.reason == "manual" and record.created_by is not None
    assert (fake_root / record.filename).exists()
    assert [a for a in _actions(db_path) if a[0] == "backup_created"] == [("backup_created", "success")]


def test_backup_ignores_database_url_and_500s_without_hardcoded_file(client_factory, tmp_path, monkeypatch):
    # D9 divergence proven over HTTP: the seed DB exists at the configured
    # URL, but backup hardcodes ROOT/data/attendance.db, which is absent
    # here, so the route 500s with FileNotFoundError.
    import app.backup_service as backup_service

    client, _ = client_factory()
    fake_root = tmp_path / "approot"
    (fake_root / "data").mkdir(parents=True)  # no attendance.db inside
    monkeypatch.setattr(backup_service, "ROOT", fake_root)
    csrf = login_admin(client, "eventadmin")
    response = client.post("/admin/backup", data={"csrf": csrf}, follow_redirects=False)
    assert response.status_code == 500


# -- audit page + consolidated audit trail ---------------------------------------------

def test_audit_page_lists_actions(http_client):
    login_admin(http_client, "admin")
    http_client.get("/admin/events/1/report.csv")
    page = http_client.get("/admin/audit")
    assert page.status_code == 200
    assert "admin_login" in page.text and "report_exported" in page.text


def test_audit_trail_records_each_action(http_client, seed_db_path):
    # One consolidated pass: failure login, success login, event create,
    # manual attendance, both exports — every action lands an audit row.
    http_client.post("/admin/login", data={"username": "admin", "password": "wrong"},
                     follow_redirects=False)
    csrf = login_admin(http_client, "admin")
    http_client.post("/admin/events", data={
        "csrf": csrf, "name": "Audit Event", "venue": "Hall", "event_date": "2027-01-10",
        "attendance_open": "2027-01-10T08:00", "event_start": "2027-01-10T09:00",
        "late_after": "2027-01-10T09:15", "attendance_close": "2027-01-10T12:00",
        "event_code": "246810",
    }, follow_redirects=False)
    http_client.post("/admin/manual-attendance", data={
        "csrf": csrf, "student_id": 1, "event_id": 1, "status": "present",
        "reason": "verified at the door",
    }, follow_redirects=False)
    http_client.get("/admin/events/1/report.csv")
    http_client.get("/admin/events/1/report.pdf")
    actions = _actions(seed_db_path)
    for expected in [("admin_login", "rejected"), ("admin_login", "success"),
                     ("event_created", "success"), ("manual_attendance", "success"),
                     ("report_exported", "success")]:
        assert expected in actions, actions
    assert actions.count(("report_exported", "success")) == 2

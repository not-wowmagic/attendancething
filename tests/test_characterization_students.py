"""Characterization: students search/import errors/regenerate-PIN/manual."""
import json
import re

from sqlalchemy import func, select

from app.models import Attendance, AuditLog, Student
from app.security import verify_password
from tests.conftest import login_admin
from tests.seed_copy import scalar, seed_session

HEADER = "student_number,first_name,last_name,program,year_level,section,pin\n"


def _audit(db_path, action):
    db = seed_session(db_path)
    try:
        return db.scalars(select(AuditLog).where(AuditLog.action == action)
                          .order_by(AuditLog.id)).all()
    finally:
        db.close()


def _students(db_path):
    db = seed_session(db_path)
    try:
        return {s.student_number: s for s in db.scalars(select(Student)).all()}
    finally:
        db.close()


# -- search --------------------------------------------------------------------

def test_search_by_name_number_program_section(http_client):
    login_admin(http_client, "staff")  # students page minimum: attendance_staff
    assert "Gabriel M Wong" in http_client.get("/admin/students?q=wong").text
    assert "Ana Cruz" not in http_client.get("/admin/students?q=wong").text
    assert "Ben Torres" in http_client.get("/admin/students?q=2026000003").text
    assert "Ana Cruz" in http_client.get("/admin/students?q=BSIT").text
    assert "Ben Torres" in http_client.get("/admin/students?q=1-2").text


def test_search_no_match_message(http_client):
    login_admin(http_client, "staff")
    response = http_client.get("/admin/students?q=zzzznomatch")
    assert "No matching students." in response.text


def test_students_page_denied_to_viewer(http_client):
    login_admin(http_client, "viewer")
    response = http_client.get("/admin/students", follow_redirects=False)
    assert response.status_code == 303


# -- import ----------------------------------------------------------------------

def _import(client, csrf, content):
    return client.post("/admin/students/import", data={"csrf": csrf},
                       files={"roster": ("roster.csv", content, "text/csv")},
                       follow_redirects=False)


def test_import_creates_and_skips_existing(http_client, seed_db_path):
    csrf = login_admin(http_client, "eventadmin")
    content = HEADER + "2026000001,Gabriel,M,Wong,BSIT,1,1-1,582193\n" \
                       "2026000020,New,One,BSIT,1,1-4,102938\n" \
                       "2026000021,New,Two,BSCS,2,1-5,475610\n"
    response = _import(http_client, csrf, content)
    assert response.status_code == 303
    assert response.headers["location"] == "/admin/students"
    students = _students(seed_db_path)
    assert set(students) == {"2026000001", "2026000002", "2026000003",
                             "2026000020", "2026000021"}
    assert verify_password(students["2026000020"].attendance_pin_hash, "102938")
    rows = _audit(seed_db_path, "student_import")
    assert len(rows) == 1 and json.loads(rows[0].metadata_json) == {"created": 2}


def test_import_missing_columns_400(http_client, seed_db_path):
    csrf = login_admin(http_client, "eventadmin")
    response = _import(http_client, csrf, "student_number,first_name\n1,A\n")
    assert response.status_code == 400
    assert "CSV requires columns:" in response.text
    assert scalar(seed_db_path, select(func.count()).select_from(Student)) == 3


def test_import_empty_file_400(http_client):
    csrf = login_admin(http_client, "eventadmin")
    assert _import(http_client, csrf, "").status_code == 400


def test_import_bad_pin_400_and_nothing_persisted(http_client, seed_db_path):
    csrf = login_admin(http_client, "eventadmin")
    # A valid row precedes the bad-PIN row: Python adds rows to the session
    # but the 400 aborts before commit, so nothing persists (verified here,
    # not assumed).
    content = HEADER + "2026000030,Good,Row,BSIT,1,1-1,123456\n" \
                       "2026000031,Bad,Pin,BSIT,1,1-1,123\n"
    response = _import(http_client, csrf, content)
    assert response.status_code == 400
    assert "PIN for 2026000031 must be at least 6 digits" in response.text
    assert "2026000030" not in _students(seed_db_path)


def test_import_requires_event_admin_and_csrf(http_client):
    staff_csrf = login_admin(http_client, "staff")
    denied = _import(http_client, staff_csrf, HEADER + "2026000040,A,B,BSIT,1,1-1,123456\n")
    assert denied.status_code == 303  # role denial redirects to login
    csrf = login_admin(http_client, "eventadmin")
    assert _import(http_client, "bogus", HEADER).status_code == 403


# -- regenerate PIN ---------------------------------------------------------------

def test_regenerate_pin_shows_once_and_rehashes(http_client, seed_db_path):
    csrf = login_admin(http_client, "eventadmin")
    before = _students(seed_db_path)["2026000001"].attendance_pin_hash
    response = http_client.post("/admin/students/1/regenerate-pin",
                                data={"csrf": csrf}, follow_redirects=False)
    assert response.status_code == 200
    assert "New attendance PIN" in response.text
    pin = re.search(r'class="pin-value"[^>]*>(\d{6})</div>', response.text).group(1)
    after = _students(seed_db_path)["2026000001"].attendance_pin_hash
    assert after != before
    assert verify_password(after, pin)
    assert not verify_password(after, "582193")
    # One-time display: the PIN does not appear on the students list page.
    assert pin not in http_client.get("/admin/students").text
    assert [r.result for r in _audit(seed_db_path, "student_pin_regenerated")] == ["success"]


def test_regenerate_pin_unknown_student_404(http_client):
    csrf = login_admin(http_client, "eventadmin")
    response = http_client.post("/admin/students/9999/regenerate-pin",
                                data={"csrf": csrf}, follow_redirects=False)
    assert response.status_code == 404
    assert "Student not found" in response.text


def test_regenerate_pin_requires_event_admin(http_client):
    csrf = login_admin(http_client, "staff")
    response = http_client.post("/admin/students/1/regenerate-pin",
                                data={"csrf": csrf}, follow_redirects=False)
    assert response.status_code == 303


# -- manual attendance -------------------------------------------------------------

def test_manual_attendance_creates_and_audits(http_client, seed_db_path):
    csrf = login_admin(http_client, "staff")
    response = http_client.post("/admin/manual-attendance", data={
        "csrf": csrf, "student_id": 3, "event_id": 1, "status": "present",
        "reason": "verified at the door",
    }, follow_redirects=False)
    assert response.status_code == 303
    assert response.headers["location"] == "/admin/students?q=3"
    attendance = scalar(seed_db_path, select(Attendance).where(Attendance.student_id == 3))
    assert attendance.status == "present" and attendance.method == "manual"
    assert attendance.manual_reason == "verified at the door"
    rows = _audit(seed_db_path, "manual_attendance")
    assert len(rows) == 1
    details = json.loads(rows[0].metadata_json)
    assert details["previous_status"] is None and details["new_status"] == "present"


def test_manual_attendance_updates_existing_status(http_client, seed_db_path):
    db = seed_session(seed_db_path)
    try:
        db.add(Attendance(event_id=1, student_id=2, status="present", method="automatic"))
        db.commit()
    finally:
        db.close()
    csrf = login_admin(http_client, "staff")
    response = http_client.post("/admin/manual-attendance", data={
        "csrf": csrf, "student_id": 2, "event_id": 1, "status": "excused",
        "reason": "medical certificate filed",
    }, follow_redirects=False)
    assert response.status_code == 303
    attendance = scalar(seed_db_path, select(Attendance).where(Attendance.student_id == 2))
    assert attendance.status == "excused" and attendance.method == "manual"
    details = json.loads(_audit(seed_db_path, "manual_attendance")[0].metadata_json)
    assert details["previous_status"] == "present" and details["new_status"] == "excused"
    assert scalar(seed_db_path, select(func.count()).select_from(Attendance)) == 1


def test_manual_attendance_validation(http_client):
    csrf = login_admin(http_client, "staff")
    bad_status = http_client.post("/admin/manual-attendance", data={
        "csrf": csrf, "student_id": 1, "event_id": 1, "status": "sleeping",
        "reason": "long enough reason",
    }, follow_redirects=False)
    assert bad_status.status_code == 400
    short_reason = http_client.post("/admin/manual-attendance", data={
        "csrf": csrf, "student_id": 1, "event_id": 1, "status": "present", "reason": "ok",
    }, follow_redirects=False)
    assert short_reason.status_code == 400
    assert "A valid status and meaningful reason are required" in short_reason.text


def test_manual_attendance_denied_to_viewer(http_client):
    csrf = login_admin(http_client, "viewer")
    response = http_client.post("/admin/manual-attendance", data={
        "csrf": csrf, "student_id": 1, "event_id": 1, "status": "present",
        "reason": "long enough reason",
    }, follow_redirects=False)
    assert response.status_code == 303

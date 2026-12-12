"""The seed_copy generator itself: shape, copy isolation, window ordering."""
from sqlalchemy import func, select

from app.database import Base
from app.models import (
    AdminUser, Attendance, AttendanceSession, AuditLog, BackupRecord, Event,
    EventCode, EventParticipant, FailedAttempt, LoginSession, Student,
)
from tests.seed_copy import build_seed_db, copy_seed_db, rows, scalar, seed_session
import pytest

TABLES = [Student, AdminUser, Event, EventParticipant, EventCode,
          AttendanceSession, FailedAttempt, Attendance, LoginSession,
          AuditLog, BackupRecord]


def test_build_creates_all_11_production_tables(tmp_path):
    path = build_seed_db(tmp_path / "seed.db")
    assert set(Base.metadata.tables) == {
        "students", "admin_users", "events", "event_participants", "event_codes",
        "attendance_sessions", "failed_attempts", "attendance", "login_sessions",
        "audit_logs", "backups",
    }
    counts = {t.__tablename__: scalar(path, select(func.count()).select_from(t)) for t in TABLES}
    assert counts["admin_users"] == 4
    assert counts["students"] == 3
    assert counts["events"] == 1
    assert counts["event_participants"] == 2
    assert counts["event_codes"] == 1
    assert counts["audit_logs"] == 1
    assert counts["backups"] == 1
    assert counts["attendance"] == 0
    assert counts["failed_attempts"] == 0
    assert counts["login_sessions"] == 0


def test_open_window_times_are_in_order(tmp_path):
    path = build_seed_db(tmp_path / "seed.db")
    db = seed_session(path)
    try:
        event = db.scalar(select(Event))
    finally:
        db.close()
    assert event.attendance_open <= event.event_start <= event.late_after <= event.attendance_close
    assert event.status == "active"


@pytest.mark.parametrize("window", ["open", "late", "upcoming", "closed"])
def test_each_window_kind_builds(tmp_path, window):
    path = build_seed_db(tmp_path / f"{window}.db", event_window=window)
    event = scalar(path, select(Event))
    assert event.attendance_open <= event.event_start <= event.late_after <= event.attendance_close


def test_no_event_variant_has_zero_events(tmp_path):
    path = build_seed_db(tmp_path / "none.db", event_window=None)
    assert scalar(path, select(func.count()).select_from(Event)) == 0


def test_copy_is_mutation_isolated_from_fixture(tmp_path):
    original = build_seed_db(tmp_path / "original.db")
    copy = copy_seed_db(original, tmp_path / "copy.db")
    db = seed_session(copy)
    try:
        db.add(Student(student_number="9999999999", first_name="X", last_name="Y",
                       program="BSIT", year_level="1", section="1-1",
                       attendance_pin_hash="x"))
        db.commit()
    finally:
        db.close()
    assert scalar(copy, select(func.count()).select_from(Student)) == 4
    assert scalar(original, select(func.count()).select_from(Student)) == 3


def test_used_session_variant_has_attendance_and_session(tmp_path):
    path = build_seed_db(tmp_path / "used.db", with_used_session=True)
    assert scalar(path, select(func.count()).select_from(AttendanceSession)) == 1
    assert scalar(path, select(func.count()).select_from(Attendance)) == 1
    session_rows = rows(path, select(AttendanceSession))
    assert session_rows[0][0].used is True

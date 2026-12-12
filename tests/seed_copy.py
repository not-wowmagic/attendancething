"""Production-shaped fixture DB generator for characterization tests.

Every later migration/parity test needs a database shaped like a real
production Python database, and tests must never mutate the fixture itself:
callers always build (or copy) a fresh DB into their own tmp_path.

Passwords here are synthetic test fixtures, except the documented demo
admin pair (`admin` / `ChangeMeNow!2026`, also in scripts/seed_demo.py)
and event code `741926`, which are the spec's seed-only exceptions.
"""
from __future__ import annotations

import shutil
from datetime import datetime, timedelta
from pathlib import Path

from sqlalchemy import create_engine, select
from sqlalchemy.orm import sessionmaker

from app.config import settings
from app.database import Base
from app.models import (
    AdminUser, Attendance, AttendanceSession, AuditLog, BackupRecord,
    Event, EventCode, EventParticipant, Student,
)
from app.security import digest, hash_password

# username -> (full_name, role, password)  (test fixtures, not real credentials)
ADMIN_USERS = {
    "admin": ("Demo Super Admin", "super_admin", "ChangeMeNow!2026"),
    "viewer": ("Test Viewer", "viewer", "viewer-test-password"),
    "staff": ("Test Staff", "attendance_staff", "staff-test-password"),
    "eventadmin": ("Test Event Admin", "event_admin", "eventadmin-test-password"),
}

_HASH_CACHE: dict[str, str] = {}


def _hash(value: str) -> str:
    if value not in _HASH_CACHE:
        _HASH_CACHE[value] = hash_password(value)
    return _HASH_CACHE[value]


def _window(kind: str, now: datetime) -> dict:
    if kind == "open":
        return dict(attendance_open=now - timedelta(minutes=30),
                    event_start=now - timedelta(minutes=10),
                    late_after=now + timedelta(minutes=10),
                    attendance_close=now + timedelta(hours=1))
    if kind == "late":
        return dict(attendance_open=now - timedelta(hours=2),
                    event_start=now - timedelta(hours=1),
                    late_after=now - timedelta(minutes=5),
                    attendance_close=now + timedelta(hours=1))
    if kind == "upcoming":
        return dict(attendance_open=now + timedelta(minutes=30),
                    event_start=now + timedelta(hours=1),
                    late_after=now + timedelta(hours=2),
                    attendance_close=now + timedelta(hours=3))
    if kind == "closed":
        return dict(attendance_open=now - timedelta(hours=3),
                    event_start=now - timedelta(hours=2),
                    late_after=now - timedelta(hours=1),
                    attendance_close=now - timedelta(minutes=1))
    raise ValueError(f"unknown event window: {kind}")


STUDENTS = [
    # student_number, first, middle, last, program, year, section, pin
    ("2026000001", "Gabriel", "M", "Wong", "BSIT", "1", "1-1", "582193"),
    ("2026000002", "Ana", "", "Cruz", "BSIT", "1", "1-1", "129384"),
    ("2026000003", "Ben", "", "Torres", "BSCS", "2", "1-2", "394857"),
]


def build_seed_db(path: Path, *, event_window: str | None = "open",
                  with_used_session: bool = False,
                  ambiguous_pair: bool = False) -> Path:
    """Create a fresh production-shaped SQLite DB at `path` and return it.

    Schema is exactly SQLAlchemy's `create_all` of the current models
    (11 tables). `event_window` picks the today's-event time window:
    open / late / upcoming / closed, or None for no event at all.
    """
    path = Path(path)
    if path.exists():
        path.unlink()
    engine = create_engine(f"sqlite:///{path}", connect_args={"check_same_thread": False})
    Base.metadata.create_all(engine)
    db = sessionmaker(bind=engine, expire_on_commit=False)()
    try:
        admins = {}
        for username, (full_name, role, password) in ADMIN_USERS.items():
            admins[username] = AdminUser(username=username, full_name=full_name,
                                         role=role, password_hash=_hash(password))
        db.add_all(admins.values())
        db.flush()

        students = {}
        rows = list(STUDENTS)
        if ambiguous_pair:
            rows += [
                ("2026000010", "Sam", "", "Lee", "BSIT", "1", "1-3", "111111"),
                ("2026000011", "Sam", "", "Lee", "BSIT", "1", "1-3", "222222"),
            ]
        for number, first, middle, last, program, year, section, pin in rows:
            students[number] = Student(
                student_number=number, first_name=first, middle_name=middle,
                last_name=last, program=program, year_level=year, section=section,
                attendance_pin_hash=_hash(pin),
            )
        db.add_all(students.values())
        db.flush()

        db.add(AuditLog(action="admin_login", result="success",
                        admin_user_id=admins["admin"].id, ip_address="127.0.0.1",
                        metadata_json="{}"))
        db.add(BackupRecord(filename="backups/2026-01-01/000000.db",
                            created_by=admins["admin"].id, reason="manual"))

        if event_window is not None:
            now = datetime.utcnow().replace(microsecond=0)
            event = Event(
                name="Seed Event", venue="Gymnasium",
                event_date=datetime.now(settings.timezone).date(),
                created_by=admins["admin"].id, **_window(event_window, now),
            )
            db.add(event)
            db.flush()
            db.add(EventCode(event_id=event.id, code_hash=digest("741926"),
                             valid_from=event.attendance_open,
                             valid_until=event.attendance_close))
            # Gabriel + Ana are eligible; Ben (2026000003) deliberately is not.
            for number in ("2026000001", "2026000002"):
                db.add(EventParticipant(event_id=event.id, student_id=students[number].id))
            if with_used_session:
                ana = students["2026000002"]
                session = AttendanceSession(
                    event_id=event.id, session_token_hash=digest("seed-session-token"),
                    csrf_token_hash=digest("seed-csrf-token"), student_id=ana.id,
                    ip_address="127.0.0.1", user_agent_hash=digest("SeedAgent"),
                    submitted_at=now, used=True,
                )
                db.add(session)
                db.flush()
                db.add(Attendance(event_id=event.id, student_id=ana.id, time_in=now,
                                  status="present", method="automatic",
                                  session_id=session.id))
            db.flush()
        db.commit()
    finally:
        db.close()
        engine.dispose()
    return path


def copy_seed_db(source: Path, dest: Path) -> Path:
    """Copy a fixture DB so a test can mutate the copy, never the original."""
    dest = Path(dest)
    shutil.copyfile(source, dest)
    return dest


def seed_session(path: Path):
    """Open a fresh ORM session on a built/copied seed DB."""
    engine = create_engine(f"sqlite:///{path}", connect_args={"check_same_thread": False})
    return sessionmaker(bind=engine, expire_on_commit=False)()


def scalar(path: Path, statement):
    db = seed_session(path)
    try:
        return db.scalar(statement)
    finally:
        db.close()


def rows(path: Path, statement):
    db = seed_session(path)
    try:
        return db.execute(statement).all()
    finally:
        db.close()

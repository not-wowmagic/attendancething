from __future__ import annotations

from datetime import datetime, timedelta

import pytest
from sqlalchemy import create_engine
from sqlalchemy.orm import sessionmaker

from app.database import Base
from app.models import AdminUser, Event, EventCode, EventParticipant, Student
from app.security import digest, hash_password


@pytest.fixture
def db(tmp_path):
    engine = create_engine(f"sqlite:///{tmp_path / 'test.db'}", connect_args={"check_same_thread": False})
    Base.metadata.create_all(engine)
    session = sessionmaker(bind=engine, expire_on_commit=False)()
    yield session
    session.close()


@pytest.fixture
def scenario(db):
    now = datetime.utcnow().replace(microsecond=0)
    student = Student(
        student_number="2026000001", first_name="Gabriel", middle_name="M", last_name="Wong",
        program="BSIT", year_level="1", section="1-1", attendance_pin_hash=hash_password("582193"),
    )
    second = Student(
        student_number="2026000002", first_name="Ana", middle_name="", last_name="Cruz",
        program="BSIT", year_level="1", section="1-1", attendance_pin_hash=hash_password("129384"),
    )
    event = Event(
        name="Test Event", venue="Gym", event_date=now.date(), attendance_open=now - timedelta(minutes=30),
        event_start=now - timedelta(minutes=10), late_after=now + timedelta(minutes=10),
        attendance_close=now + timedelta(hours=1),
    )
    db.add_all([student, second, event])
    db.flush()
    db.add_all([
        EventParticipant(event_id=event.id, student_id=student.id),
        EventParticipant(event_id=event.id, student_id=second.id),
        EventCode(event_id=event.id, code_hash=digest("741926"), valid_from=event.attendance_open, valid_until=event.attendance_close),
    ])
    db.commit()
    return now, event, student, second

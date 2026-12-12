from __future__ import annotations

from datetime import datetime, timedelta

import pytest
from sqlalchemy import create_engine
from sqlalchemy.orm import sessionmaker

from fastapi.testclient import TestClient
from sqlalchemy import create_engine as _create_engine

from app.database import Base, get_db
from app.main import app
from app.models import AdminUser, Event, EventCode, EventParticipant, Student
from app.security import digest, hash_password
from tests.seed_copy import ADMIN_USERS, build_seed_db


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


@pytest.fixture
def seed_db_path(tmp_path):
    """Fresh production-shaped fixture DB per test (see tests/seed_copy.py)."""
    return build_seed_db(tmp_path / "seed.db")


def make_client(db_path):
    """TestClient bound to a seed DB file instead of settings.database_url."""
    engine = _create_engine(f"sqlite:///{db_path}", connect_args={"check_same_thread": False})
    factory = sessionmaker(bind=engine, expire_on_commit=False)

    def override_get_db():
        db = factory()
        try:
            yield db
        finally:
            db.close()

    class BoundClient(TestClient):
        """Re-applies this client's DB override before every request.

        `app.dependency_overrides` is global to the shared app object, so
        building a second client would silently rebind the first one to
        the second DB (sol-loop S1). Rebinding on each request keeps
        interleaved multi-client tests correct.
        """

        def request(self, method, url, **kwargs):
            app.dependency_overrides[get_db] = override_get_db
            return super().request(method, url, **kwargs)

    app.dependency_overrides[get_db] = override_get_db
    client = BoundClient(app, raise_server_exceptions=False)
    return client, engine


@pytest.fixture
def http_client(seed_db_path):
    client, engine = make_client(seed_db_path)
    yield client
    app.dependency_overrides.clear()
    engine.dispose()


@pytest.fixture
def client_factory(tmp_path):
    """Build a client+DB with seed_copy options: client_factory(event_window='upcoming')."""
    made = []

    def factory(**kwargs):
        counter = len(made)
        db_path = build_seed_db(tmp_path / f"seed{counter}.db", **kwargs)
        client, engine = make_client(db_path)
        made.append(engine)
        return client, db_path

    yield factory
    app.dependency_overrides.clear()
    for engine in made:
        engine.dispose()


def login_admin(client, username="admin"):
    """Log in through the real form; returns the CSRF cookie value."""
    password = ADMIN_USERS[username][2]
    response = client.post("/admin/login", data={"username": username, "password": password},
                           follow_redirects=False)
    assert response.status_code == 303, response.text
    return client.cookies.get("admin_csrf")


def public_csrf(client):
    """GET / to establish a public session; returns its CSRF cookie value."""
    response = client.get("/")
    assert response.status_code == 200, response.text
    return client.cookies.get("attendance_csrf")

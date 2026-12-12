"""Characterization: admin login/logout/expiry + role matrix.

Actual Python behavior encoded here (not the Go target in the spec):
- insufficient role redirects 303 to /admin/login (admin_context), never 403;
- expired/deactivated sessions likewise redirect to login;
- login has NO rate limiting in Python (Go adds one in PR-04).
"""
from datetime import datetime, timedelta

import pytest
from sqlalchemy import func, select

from app.models import AdminUser, AuditLog, LoginSession
from app.security import digest, hash_password
from tests.conftest import login_admin
from tests.seed_copy import ADMIN_USERS, scalar, seed_session

ROLE_ORDER = ["viewer", "attendance_staff", "event_admin", "super_admin"]
ROLE_USERNAME = {"viewer": "viewer", "attendance_staff": "staff",
                 "event_admin": "eventadmin", "super_admin": "admin"}
ROLE_LEVEL = {role: i for i, role in enumerate(ROLE_ORDER)}

# (route, minimum role per route handler in app/main.py)
ROUTES = [
    ("/admin", "viewer"),
    ("/admin/dashboard.json", "viewer"),
    ("/admin/events", "event_admin"),
    ("/admin/students", "attendance_staff"),
    ("/admin/sessions", "event_admin"),
    ("/admin/users", "super_admin"),
    ("/admin/audit", "super_admin"),
    ("/admin/events/1/report.csv", "viewer"),
    ("/admin/events/1/report.pdf", "viewer"),
]


def _audit(db_path, action):
    db = seed_session(db_path)
    try:
        return db.scalars(select(AuditLog).where(AuditLog.action == action)).all()
    finally:
        db.close()


# -- login -------------------------------------------------------------------

def test_login_page_renders(http_client):
    response = http_client.get("/admin/login")
    assert response.status_code == 200
    assert "Admin sign in" in response.text


def test_login_success_redirects_and_audits(http_client, seed_db_path):
    response = http_client.post("/admin/login", data={
        "username": "admin", "password": ADMIN_USERS["admin"][2],
    }, follow_redirects=False)
    assert response.status_code == 303
    assert response.headers["location"] == "/admin"
    assert http_client.cookies.get("admin_session")
    assert http_client.cookies.get("admin_csrf")
    rows = _audit(seed_db_path, "admin_login")
    # seed_copy plants one historical success row; the new login adds another.
    assert [r.result for r in rows] == ["success", "success"]
    assert rows[-1].admin_user_id == 1
    session = scalar(seed_db_path, select(LoginSession))
    assert session.expires_at > datetime.utcnow() + timedelta(hours=11)


def test_login_wrong_password_401_and_audit(http_client, seed_db_path):
    response = http_client.post("/admin/login", data={
        "username": "admin", "password": "wrong-password",
    }, follow_redirects=False)
    assert response.status_code == 401
    assert "Invalid username or password." in response.text
    rows = _audit(seed_db_path, "admin_login")
    assert [r.result for r in rows] == ["success", "rejected"]  # seed row + this attempt
    assert scalar(seed_db_path, select(func.count()).select_from(LoginSession)) == 0


def test_login_unknown_username_same_generic_401(http_client):
    response = http_client.post("/admin/login", data={
        "username": "nosuchuser", "password": "whatever-pass",
    }, follow_redirects=False)
    assert response.status_code == 401
    assert "Invalid username or password." in response.text


def test_login_inactive_user_rejected(http_client, seed_db_path):
    db = seed_session(seed_db_path)
    try:
        db.add(AdminUser(username="inactive", full_name="Inactive",
                         role="viewer", active=False,
                         password_hash=hash_password("inactive-test-password")))
        db.commit()
    finally:
        db.close()
    response = http_client.post("/admin/login", data={
        "username": "inactive", "password": "inactive-test-password",
    }, follow_redirects=False)
    assert response.status_code == 401


def test_login_has_no_rate_limit_in_python(http_client):
    # Divergence vs Go target: repeated failures never produce 429.
    for _ in range(6):
        response = http_client.post("/admin/login", data={
            "username": "admin", "password": "wrong-password",
        }, follow_redirects=False)
        assert response.status_code == 401


# -- logout / expiry -----------------------------------------------------------

def test_logout_invalidates_session_and_audits(http_client, seed_db_path):
    csrf = login_admin(http_client, "admin")
    response = http_client.post("/admin/logout", data={"csrf": csrf}, follow_redirects=False)
    assert response.status_code == 303
    assert response.headers["location"] == "/admin/login"
    assert scalar(seed_db_path, select(func.count()).select_from(LoginSession)) == 0
    assert [r.result for r in _audit(seed_db_path, "admin_logout")] == ["success"]
    assert http_client.get("/admin", follow_redirects=False).status_code == 303


def test_logout_bad_csrf_403_and_session_survives(http_client):
    login_admin(http_client, "admin")
    response = http_client.post("/admin/logout", data={"csrf": "bogus"}, follow_redirects=False)
    assert response.status_code == 403
    assert http_client.get("/admin", follow_redirects=False).status_code == 200


def test_expired_session_redirects_to_login(http_client, seed_db_path):
    db = seed_session(seed_db_path)
    try:
        admin = db.scalar(select(AdminUser).where(AdminUser.username == "admin"))
        db.add(LoginSession(token_hash=digest("expired-token"), csrf_token_hash=digest("x"),
                            admin_user_id=admin.id,
                            expires_at=datetime.utcnow() - timedelta(minutes=1)))
        db.commit()
    finally:
        db.close()
    http_client.cookies.set("admin_session", "expired-token")
    response = http_client.get("/admin", follow_redirects=False)
    assert response.status_code == 303
    assert response.headers["location"] == "/admin/login"


def test_deactivated_user_session_stops_working(http_client, seed_db_path):
    csrf = login_admin(http_client, "viewer")
    assert csrf
    assert http_client.get("/admin", follow_redirects=False).status_code == 200
    db = seed_session(seed_db_path)
    try:
        user = db.scalar(select(AdminUser).where(AdminUser.username == "viewer"))
        user.active = False
        db.commit()
    finally:
        db.close()
    assert http_client.get("/admin", follow_redirects=False).status_code == 303


def test_dashboard_json_shape_and_counts(client_factory):
    client, _ = client_factory(with_used_session=True)
    login_admin(client, "viewer")  # dashboard.json minimum role: viewer
    body = client.get("/admin/dashboard.json").json()
    assert body["event"] == "Seed Event"
    assert body["expected"] == 2
    assert body["present"] == 1 and body["late"] == 0
    assert body["remaining"] == 1 and body["rate"] == 50.0
    assert body["recent"][0]["name"] == "Ana Cruz"
    assert body["recent"][0]["status"] == "Present"
    assert body["groups"] == [{"name": "BSIT", "count": 1}]
    assert body["server_time"]


# -- role matrix -----------------------------------------------------------------

@pytest.mark.parametrize("route,minimum", ROUTES)
@pytest.mark.parametrize("role", ROLE_ORDER)
def test_role_matrix_get_routes(client_factory, route, minimum, role):
    client, _ = client_factory()
    login_admin(client, ROLE_USERNAME[role])
    response = client.get(route, follow_redirects=False)
    if ROLE_LEVEL[role] >= ROLE_LEVEL[minimum]:
        assert response.status_code == 200, f"{role} → {route}"
    else:
        # Python behavior: role denial is a 303 redirect to login, not 403.
        assert response.status_code == 303, f"{role} → {route}"
        assert response.headers["location"] == "/admin/login"


@pytest.mark.parametrize("route,minimum", ROUTES)
def test_unauthenticated_redirects_to_login(http_client, route, minimum):
    response = http_client.get(route, follow_redirects=False)
    assert response.status_code == 303, route
    assert response.headers["location"] == "/admin/login"

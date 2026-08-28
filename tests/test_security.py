from app.models import AdminUser
from app.security import has_role, hash_password, verify_password


def test_argon2_password_hashing():
    stored = hash_password("correct horse battery staple")
    assert "correct horse" not in stored
    assert verify_password(stored, "correct horse battery staple")
    assert not verify_password(stored, "wrong")


def test_roles_are_hierarchical():
    staff = AdminUser(username="staff", full_name="Staff", password_hash="x", role="attendance_staff", active=True)
    assert has_role(staff, "viewer")
    assert has_role(staff, "attendance_staff")
    assert not has_role(staff, "event_admin")

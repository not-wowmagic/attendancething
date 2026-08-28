from __future__ import annotations

import hashlib
import hmac
import secrets
from datetime import datetime, timedelta

from argon2 import PasswordHasher
from argon2.exceptions import InvalidHashError, VerificationError
from sqlalchemy import select
from sqlalchemy.orm import Session

from .models import AdminUser, LoginSession


hasher = PasswordHasher(time_cost=2, memory_cost=19456, parallelism=1)


def hash_password(value: str) -> str:
    return hasher.hash(value)


def verify_password(stored: str, supplied: str) -> bool:
    try:
        return hasher.verify(stored, supplied)
    except (VerificationError, InvalidHashError):
        return False


def digest(value: str) -> str:
    return hashlib.sha256(value.encode()).hexdigest()


def matches_digest(stored: str, supplied: str) -> bool:
    return hmac.compare_digest(stored, digest(supplied))


def new_token() -> str:
    return secrets.token_urlsafe(32)


def new_admin_session(db: Session, user: AdminUser) -> tuple[str, str]:
    token, csrf = new_token(), new_token()
    db.add(LoginSession(
        token_hash=digest(token), csrf_token_hash=digest(csrf), admin_user_id=user.id,
        expires_at=datetime.utcnow() + timedelta(hours=12),
    ))
    db.flush()
    return token, csrf


def get_admin_session(db: Session, token: str | None) -> LoginSession | None:
    if not token:
        return None
    return db.scalar(select(LoginSession).where(
        LoginSession.token_hash == digest(token), LoginSession.expires_at > datetime.utcnow()
    ))


ROLE_LEVEL = {"viewer": 0, "attendance_staff": 1, "event_admin": 2, "super_admin": 3}


def has_role(user: AdminUser, minimum: str) -> bool:
    return bool(user.active and ROLE_LEVEL.get(user.role, -1) >= ROLE_LEVEL[minimum])

from __future__ import annotations

from datetime import datetime, timedelta

from sqlalchemy import delete, update

from app.config import settings
from app.database import init_db, session_scope
from app.models import AttendanceSession, FailedAttempt, LoginSession


if __name__ == "__main__":
    init_db()
    cutoff = datetime.utcnow() - timedelta(days=settings.session_retention_days)
    with session_scope() as db:
        attempts = db.execute(delete(FailedAttempt).where(FailedAttempt.attempted_at < cutoff)).rowcount
        sessions = db.execute(update(AttendanceSession).where(AttendanceSession.first_seen < cutoff).values(
            ip_address="", user_agent_hash=""
        )).rowcount
        logins = db.execute(delete(LoginSession).where(LoginSession.expires_at < datetime.utcnow())).rowcount
    print(f"scrubbed attendance_sessions={sessions} deleted_failed_attempts={attempts} expired_logins={logins}")

from __future__ import annotations

import json
from dataclasses import dataclass
from datetime import datetime, timedelta

from sqlalchemy import func, or_, select
from sqlalchemy.exc import IntegrityError
from sqlalchemy.orm import Session

from .models import (
    Attendance, AttendanceSession, AuditLog, Event, EventParticipant,
    FailedAttempt, Student,
)
from .security import digest, matches_digest


@dataclass
class AttendanceError(Exception):
    code: str
    message: str
    retry_after: int | None = None


def audit(db: Session, action: str, result: str, *, event_id=None, student_id=None,
          session_id=None, admin_user_id=None, ip="", details=None) -> None:
    db.add(AuditLog(
        action=action, result=result, event_id=event_id, student_id=student_id,
        session_id=session_id, admin_user_id=admin_user_id, ip_address=ip,
        metadata_json=json.dumps(details or {}, separators=(",", ":")),
    ))


def active_event(db: Session, now: datetime) -> Event | None:
    return db.scalar(select(Event).where(
        Event.status == "active", Event.attendance_open <= now, Event.attendance_close >= now
    ).order_by(Event.attendance_open.desc()))


def find_current_event(db: Session, now: datetime) -> Event | None:
    return db.scalar(select(Event).where(
        Event.status == "active", Event.event_date == now.date()
    ).order_by(Event.attendance_open.desc()))


def get_or_create_public_session(db: Session, event: Event, raw_token: str | None,
                                 csrf: str | None, ip: str, user_agent: str) -> tuple[AttendanceSession, str, str]:
    session = None
    if raw_token:
        session = db.scalar(select(AttendanceSession).where(
            AttendanceSession.event_id == event.id,
            AttendanceSession.session_token_hash == digest(raw_token),
        ))
    if session:
        return session, raw_token, csrf or ""
    from .security import new_token
    raw_token, csrf = new_token(), new_token()
    session = AttendanceSession(
        event_id=event.id, session_token_hash=digest(raw_token), csrf_token_hash=digest(csrf),
        ip_address=ip[:64], user_agent_hash=digest(user_agent[:1000]),
    )
    db.add(session)
    db.flush()
    return session, raw_token, csrf


def check_rate_limit(db: Session, event_id: int, identity: str, session_hash: str, ip: str, now: datetime) -> None:
    since = now - timedelta(minutes=10)
    count = db.scalar(select(func.count(FailedAttempt.id)).where(
        FailedAttempt.event_id == event_id, FailedAttempt.attempted_at >= since,
        or_(
            FailedAttempt.student_number == identity,
            FailedAttempt.session_hash == session_hash,
            FailedAttempt.ip_address == ip,
        ),
    )) or 0
    if count >= 5:
        audit(db, "rate_limit_triggered", "rejected", event_id=event_id, ip=ip,
              details={"scope": "attendance", "identity_hash": digest(identity)})
        db.commit()
        raise AttendanceError("rate_limited", "Too many incorrect attempts. Wait 10 minutes and try again.", 600)


def record_failure(db: Session, event: Event, identity: str, session: AttendanceSession, ip: str, reason: str) -> None:
    db.add(FailedAttempt(
        event_id=event.id, student_number=identity, session_hash=session.session_token_hash,
        ip_address=ip[:64],
    ))
    audit(db, "attendance_invalid_attempt", "rejected", event_id=event.id,
          session_id=session.id, ip=ip, details={"reason": reason})
    db.commit()


def submit_attendance(db: Session, *, event: Event, session: AttendanceSession, csrf: str,
                      first_name: str, last_name: str, section: str,
                      ip: str, now: datetime) -> Attendance:
    if not matches_digest(session.csrf_token_hash, csrf):
        raise AttendanceError("invalid_request", "This form expired. Refresh the page and try again.")
    if now < event.attendance_open:
        raise AttendanceError("not_open", "Attendance is not open yet.")
    if now > event.attendance_close:
        raise AttendanceError("closed", "Attendance is already closed.")
    identity = "|".join(part.strip().casefold() for part in (first_name, last_name, section))
    check_rate_limit(db, event.id, identity, session.session_token_hash, ip, now)

    if session.used and not session.override_allowed:
        existing = db.scalar(select(Attendance).where(Attendance.session_id == session.id))
        audit(db, "device_reuse_attempt", "rejected", event_id=event.id, student_id=session.student_id,
              session_id=session.id, ip=ip)
        db.commit()
        raise AttendanceError("device_used", "Attendance was already submitted from this device for this event.")

    students = db.scalars(select(Student).where(
        Student.status == "active",
        Student.first_name.ilike(first_name.strip()),
        Student.last_name.ilike(last_name.strip()),
        Student.section.ilike(section.strip()),
    )).all()
    if not students:
        record_failure(db, event, identity, session, ip, "student_not_found")
        raise AttendanceError("student_not_found", "We couldn't find a matching student. Check the spelling and section.")
    if len(students) > 1:
        record_failure(db, event, identity, session, ip, "ambiguous_student")
        raise AttendanceError("ambiguous_student", "More than one student matches. Please ask attendance staff for help.")
    student = students[0]

    eligible = db.scalar(select(EventParticipant.id).where(
        EventParticipant.event_id == event.id, EventParticipant.student_id == student.id
    ))
    if not eligible:
        audit(db, "attendance_submission", "not_eligible", event_id=event.id, student_id=student.id, session_id=session.id, ip=ip)
        db.commit()
        raise AttendanceError("not_eligible", "This student is not eligible for this event.")

    existing = db.scalar(select(Attendance).where(
        Attendance.event_id == event.id, Attendance.student_id == student.id
    ))
    if existing:
        audit(db, "duplicate_attendance_attempt", "rejected", event_id=event.id, student_id=student.id,
              session_id=session.id, ip=ip)
        db.commit()
        raise AttendanceError("duplicate", "Attendance is already recorded for this student.")

    attendance = Attendance(
        event_id=event.id, student_id=student.id, time_in=now,
        status="late" if now > event.late_after else "present", method="automatic", session_id=session.id,
    )
    db.add(attendance)
    session.used = True
    session.override_allowed = False
    session.student_id = student.id
    session.submitted_at = now
    audit(db, "attendance_submitted", "success", event_id=event.id, student_id=student.id,
          session_id=session.id, ip=ip, details={"status": attendance.status})
    try:
        db.commit()
    except IntegrityError:
        db.rollback()
        existing = db.scalar(select(Attendance).where(
            Attendance.event_id == event.id, Attendance.student_id == student.id
        ))
        if existing:
            raise AttendanceError("duplicate", "Attendance is already recorded for this student.")
        raise
    db.refresh(attendance)
    return attendance

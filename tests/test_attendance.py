from datetime import timedelta

import pytest
from sqlalchemy.exc import IntegrityError

from app.attendance_service import AttendanceError, get_or_create_public_session, submit_attendance
from app.models import Attendance


def public_session(db, event, token=None):
    session, token, csrf = get_or_create_public_session(db, event, token, None, "10.20.1.22", "Test Phone")
    db.commit()
    return session, token, csrf


def submit(db, scenario, session, csrf, **overrides):
    now, event, student, _ = scenario
    values = dict(event=event, session=session, csrf=csrf, first_name=student.first_name,
                  last_name=student.last_name, section=student.section, ip="10.20.1.22", now=now)
    values.update(overrides)
    return submit_attendance(db, **values)


def test_valid_attendance_and_duplicate(db, scenario):
    session, _, csrf = public_session(db, scenario[1])
    attendance = submit(db, scenario, session, csrf)
    assert attendance.status == "present"
    second_session, _, second_csrf = public_session(db, scenario[1])
    with pytest.raises(AttendanceError, match="already recorded") as exc:
        submit(db, scenario, second_session, second_csrf)
    assert exc.value.code == "duplicate"


def test_device_session_cannot_submit_another_student(db, scenario):
    session, _, csrf = public_session(db, scenario[1])
    submit(db, scenario, session, csrf)
    with pytest.raises(AttendanceError) as exc:
        submit(db, scenario, session, csrf, first_name=scenario[3].first_name, last_name="Cruz", section=scenario[3].section)
    assert exc.value.code == "device_used"


def test_audited_override_allows_exactly_one_more_submission(db, scenario):
    session, _, csrf = public_session(db, scenario[1])
    submit(db, scenario, session, csrf)
    session.override_allowed = True
    db.commit()
    second = submit(db, scenario, session, csrf, first_name=scenario[3].first_name, last_name="Cruz", section=scenario[3].section)
    assert second.student_id == scenario[3].id
    assert session.used and not session.override_allowed


def test_missing_student_rate_limit(db, scenario):
    session, _, csrf = public_session(db, scenario[1])
    for _ in range(5):
        with pytest.raises(AttendanceError) as exc:
            submit(db, scenario, session, csrf, first_name="Nobody")
        assert exc.value.code == "student_not_found"
    with pytest.raises(AttendanceError) as exc:
        submit(db, scenario, session, csrf, first_name="Nobody")
    assert exc.value.code == "rate_limited"


def test_unknown_student_and_window(db, scenario):
    session, _, csrf = public_session(db, scenario[1])
    with pytest.raises(AttendanceError) as exc:
        submit(db, scenario, session, csrf, first_name="Nobody")
    assert exc.value.code == "student_not_found"
    session2, _, csrf2 = public_session(db, scenario[1])
    with pytest.raises(AttendanceError) as exc:
        submit(db, scenario, session2, csrf2, now=scenario[1].attendance_close + timedelta(seconds=1))
    assert exc.value.code == "closed"


def test_late_attendance(db, scenario):
    session, _, csrf = public_session(db, scenario[1])
    attendance = submit(db, scenario, session, csrf, now=scenario[1].late_after + timedelta(seconds=1))
    assert attendance.status == "late"


def test_database_is_final_duplicate_authority(db, scenario):
    _, event, student, _ = scenario
    db.add_all([
        Attendance(event_id=event.id, student_id=student.id, status="present"),
        Attendance(event_id=event.id, student_id=student.id, status="present"),
    ])
    with pytest.raises(IntegrityError):
        db.commit()

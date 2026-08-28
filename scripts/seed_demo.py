from __future__ import annotations

import csv
import secrets
from datetime import datetime, timedelta, timezone

from sqlalchemy import select

from app.config import ROOT, settings
from app.database import init_db, session_scope
from app.models import AdminUser, Attendance, Event, EventCode, EventParticipant, Student
from app.security import digest, hash_password


PROGRAMS = ["BSIT", "BSCS", "BSIS", "BSCpE"]


def utc_naive(local: datetime) -> datetime:
    return local.astimezone(timezone.utc).replace(tzinfo=None)


def main() -> None:
    init_db()
    pins_file = ROOT / "data" / "demo_pins.csv"
    with session_scope() as db:
        admin = db.scalar(select(AdminUser).where(AdminUser.username == "admin"))
        if not admin:
            admin = AdminUser(username="admin", full_name="Demo Super Admin", role="super_admin", password_hash=hash_password("ChangeMeNow!2026"))
            db.add(admin)
            db.flush()

        existing_count = db.query(Student).count()
        generated: list[tuple[str, str]] = []
        if existing_count < 1000:
            for i in range(existing_count + 1, 1001):
                number = f"2026{i:06d}"
                pin = f"{secrets.randbelow(1_000_000):06d}"
                student = Student(
                    student_number=number, first_name=f"Student{i}", middle_name="", last_name=f"Demo{i:04d}",
                    program=PROGRAMS[(i - 1) % len(PROGRAMS)], year_level=str((i - 1) % 4 + 1),
                    section=f"1-{(i - 1) % 15 + 1}", attendance_pin_hash=hash_password(pin),
                )
                db.add(student)
                generated.append((number, pin))
            db.flush()

        today = datetime.now(settings.timezone).replace(hour=7, minute=45, second=0, microsecond=0)
        if not db.scalar(select(Event.id).where(Event.name == "Demo General Assembly", Event.event_date == today.date())):
            event = Event(
                name="Demo General Assembly", description="Offline attendance demonstration", venue="University Gymnasium",
                event_date=today.date(), attendance_open=utc_naive(today), event_start=utc_naive(today.replace(hour=8, minute=0)),
                late_after=utc_naive(today.replace(hour=8, minute=15)), attendance_close=utc_naive(today.replace(hour=23, minute=59)),
                created_by=admin.id,
            )
            db.add(event)
            db.flush()
            db.add(EventCode(event_id=event.id, code_hash=digest("741926"), valid_from=event.attendance_open, valid_until=event.attendance_close))
            db.add_all(EventParticipant(event_id=event.id, student_id=id_) for id_ in db.scalars(select(Student.id)))
            db.flush()
            for student_id in list(db.scalars(select(Student.id).limit(120))):
                db.add(Attendance(event_id=event.id, student_id=student_id, time_in=event.event_start, status="present", method="automatic"))

        for offset in range(1, 10):
            day = today - timedelta(days=offset * 7)
            name = f"Demo Event {offset + 1}"
            if db.scalar(select(Event.id).where(Event.name == name)):
                continue
            db.add(Event(
                name=name, description="Historical demo event", venue="Campus Hall", event_date=day.date(),
                attendance_open=utc_naive(day), event_start=utc_naive(day.replace(hour=8, minute=0)),
                late_after=utc_naive(day.replace(hour=8, minute=15)), attendance_close=utc_naive(day.replace(hour=9)),
                status="closed", created_by=admin.id,
            ))

    if generated:
        write_header = not pins_file.exists()
        with pins_file.open("a", newline="", encoding="utf-8") as stream:
            writer = csv.writer(stream)
            if write_header:
                writer.writerow(["student_number", "pin"])
            writer.writerows(generated)
    print("Seed complete: admin / ChangeMeNow!2026, event code 741926")
    print(f"Demo student PINs: {pins_file}")


if __name__ == "__main__":
    main()

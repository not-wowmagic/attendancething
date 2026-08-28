from __future__ import annotations

import csv
import io
import secrets
from datetime import date, datetime, timedelta, timezone
from pathlib import Path

from fastapi import Depends, FastAPI, File, Form, HTTPException, Request, UploadFile
from fastapi.responses import HTMLResponse, RedirectResponse, Response, StreamingResponse
from fastapi.staticfiles import StaticFiles
from fastapi.templating import Jinja2Templates
from sqlalchemy import func, or_, select
from sqlalchemy.orm import Session

from .attendance_service import AttendanceError, audit, get_or_create_public_session, submit_attendance
from .backup_service import create_backup
from .config import ROOT, settings
from .database import get_db, init_db
from .models import (
    AdminUser, Attendance, AttendanceSession, AuditLog, Event, EventCode,
    EventParticipant, LoginSession, Student,
)
from .security import digest, get_admin_session, has_role, hash_password, matches_digest, new_admin_session, verify_password


app = FastAPI(title="Local School Attendance", docs_url=None, redoc_url=None)
app.mount("/static", StaticFiles(directory=ROOT / "app" / "static"), name="static")
templates = Jinja2Templates(directory=ROOT / "app" / "templates")


def utcnow() -> datetime:
    return datetime.utcnow()


def local_now() -> datetime:
    return datetime.now(settings.timezone)


def to_utc_naive(value: str) -> datetime:
    local = datetime.fromisoformat(value).replace(tzinfo=settings.timezone)
    return local.astimezone(timezone.utc).replace(tzinfo=None)


def local_time(value: datetime | None, fmt: str = "%b %d, %Y %I:%M:%S %p") -> str:
    if not value:
        return "-"
    return value.replace(tzinfo=timezone.utc).astimezone(settings.timezone).strftime(fmt)


templates.env.filters["localtime"] = local_time


@app.on_event("startup")
def startup() -> None:
    init_db()


def client_ip(request: Request) -> str:
    return (request.client.host if request.client else "")[:64]


def current_event(db: Session) -> Event | None:
    today = local_now().date()
    return db.scalar(select(Event).where(Event.status == "active", Event.event_date == today).order_by(Event.attendance_open.desc()))


def admin_context(request: Request, db: Session, minimum: str = "viewer") -> tuple[LoginSession, AdminUser]:
    session = get_admin_session(db, request.cookies.get("admin_session"))
    if not session or not has_role(session.user, minimum):
        raise HTTPException(status_code=303, headers={"Location": "/admin/login"})
    return session, session.user


def check_admin_csrf(session: LoginSession, csrf: str) -> None:
    if not matches_digest(session.csrf_token_hash, csrf):
        raise HTTPException(403, "Invalid CSRF token")


@app.get("/health")
def health(db: Session = Depends(get_db)):
    db.scalar(select(func.count(Event.id)))
    return {"status": "ok", "time": local_now().isoformat(), "offline": True}


@app.get("/generate_204")
@app.get("/gen_204")
@app.get("/hotspot-detect.html")
@app.get("/ncsi.txt")
@app.get("/connecttest.txt")
def captive_probe():
    return RedirectResponse("/", status_code=302)


@app.get("/", response_class=HTMLResponse)
def attendance_form(request: Request, db: Session = Depends(get_db)):
    event = current_event(db)
    if not event:
        return templates.TemplateResponse(request, "attendance.html", {"event": None, "message": "No attendance event is scheduled today."})
    session, token, csrf = get_or_create_public_session(
        db, event, request.cookies.get("attendance_session"), request.cookies.get("attendance_csrf"),
        client_ip(request), request.headers.get("user-agent", ""),
    )
    db.commit()
    if session.used and not session.override_allowed:
        attendance = db.scalar(select(Attendance).where(Attendance.session_id == session.id))
        if attendance:
            db.refresh(attendance, ["student"])
            response = templates.TemplateResponse(request, "result.html", {"event": event, "attendance": attendance})
        else:
            response = templates.TemplateResponse(request, "attendance.html", {"event": event, "message": "This device has already been used for this event.", "locked": True, "csrf": csrf})
    else:
        now = utcnow()
        message = "A staff member approved one additional submission from this device." if session.override_allowed else "Attendance is not open yet." if now < event.attendance_open else "Attendance is already closed." if now > event.attendance_close else None
        response = templates.TemplateResponse(request, "attendance.html", {"event": event, "csrf": csrf, "message": message, "locked": bool(message) and not session.override_allowed})
    response.set_cookie("attendance_session", token, httponly=True, secure=settings.secure_cookies, samesite="strict", max_age=86400)
    response.set_cookie("attendance_csrf", csrf, httponly=True, secure=settings.secure_cookies, samesite="strict", max_age=86400)
    return response


@app.post("/attendance", response_class=HTMLResponse)
def attendance_submit(
    request: Request,
    first_name: str = Form(...), last_name: str = Form(...), section: str = Form(...),
    csrf: str = Form(...), db: Session = Depends(get_db),
):
    event = current_event(db)
    if not event:
        return templates.TemplateResponse(request, "attendance.html", {"event": None, "message": "No attendance event is scheduled today."}, status_code=409)
    session, token, csrf_cookie = get_or_create_public_session(
        db, event, request.cookies.get("attendance_session"), request.cookies.get("attendance_csrf"),
        client_ip(request), request.headers.get("user-agent", ""),
    )
    db.commit()
    try:
        attendance = submit_attendance(
            db, event=event, session=session, csrf=csrf, first_name=first_name,
            last_name=last_name, section=section, ip=client_ip(request), now=utcnow(),
        )
        db.refresh(attendance, ["student"])
        response = templates.TemplateResponse(request, "result.html", {"event": event, "attendance": attendance})
    except AttendanceError as exc:
        response = templates.TemplateResponse(request, "attendance.html", {
            "event": event, "csrf": csrf_cookie, "message": exc.message, "error_code": exc.code,
            "locked": exc.code in {"device_used", "duplicate", "closed"}, "first_name": first_name,
            "last_name": last_name, "section": section,
        }, status_code=429 if exc.code == "rate_limited" else 400)
        if exc.retry_after:
            response.headers["Retry-After"] = str(exc.retry_after)
    response.set_cookie("attendance_session", token, httponly=True, secure=settings.secure_cookies, samesite="strict", max_age=86400)
    response.set_cookie("attendance_csrf", csrf_cookie, httponly=True, secure=settings.secure_cookies, samesite="strict", max_age=86400)
    return response


@app.get("/admin/login", response_class=HTMLResponse)
def login_page(request: Request):
    return templates.TemplateResponse(request, "login.html", {})


@app.post("/admin/login")
def login(request: Request, username: str = Form(...), password: str = Form(...), db: Session = Depends(get_db)):
    user = db.scalar(select(AdminUser).where(AdminUser.username == username.strip()))
    if not user or not user.active or not verify_password(user.password_hash, password):
        audit(db, "admin_login", "rejected", ip=client_ip(request), details={"username": username[:80]})
        db.commit()
        return templates.TemplateResponse(request, "login.html", {"error": "Invalid username or password."}, status_code=401)
    token, csrf = new_admin_session(db, user)
    audit(db, "admin_login", "success", admin_user_id=user.id, ip=client_ip(request))
    db.commit()
    response = RedirectResponse("/admin", status_code=303)
    response.set_cookie("admin_session", token, httponly=True, secure=settings.secure_cookies, samesite="strict", max_age=43200)
    response.set_cookie("admin_csrf", csrf, httponly=True, secure=settings.secure_cookies, samesite="strict", max_age=43200)
    return response


@app.post("/admin/logout")
def logout(request: Request, csrf: str = Form(...), db: Session = Depends(get_db)):
    session, user = admin_context(request, db)
    check_admin_csrf(session, csrf)
    audit(db, "admin_logout", "success", admin_user_id=user.id, ip=client_ip(request))
    db.delete(session)
    db.commit()
    response = RedirectResponse("/admin/login", status_code=303)
    response.delete_cookie("admin_session")
    response.delete_cookie("admin_csrf")
    return response


def dashboard_data(db: Session, event: Event | None) -> dict:
    if not event:
        return {"event": None, "expected": 0, "present": 0, "late": 0, "remaining": 0, "rate": 0, "recent": [], "groups": []}
    expected = db.scalar(select(func.count(EventParticipant.id)).where(EventParticipant.event_id == event.id)) or 0
    present = db.scalar(select(func.count(Attendance.id)).where(Attendance.event_id == event.id, Attendance.status == "present")) or 0
    late = db.scalar(select(func.count(Attendance.id)).where(Attendance.event_id == event.id, Attendance.status == "late")) or 0
    recent = db.execute(select(Attendance, Student).join(Student).where(Attendance.event_id == event.id).order_by(Attendance.time_in.desc()).limit(10)).all()
    groups = db.execute(select(Student.program, func.count(Attendance.id)).join(Attendance, Attendance.student_id == Student.id).where(Attendance.event_id == event.id).group_by(Student.program).order_by(Student.program)).all()
    checked = present + late
    return {
        "event": event, "expected": expected, "present": present, "late": late,
        "remaining": max(expected - checked, 0), "rate": round(checked * 100 / expected, 1) if expected else 0,
        "recent": recent, "groups": groups,
    }


@app.get("/admin", response_class=HTMLResponse)
def dashboard(request: Request, db: Session = Depends(get_db)):
    session, user = admin_context(request, db)
    data = dashboard_data(db, current_event(db))
    return templates.TemplateResponse(request, "dashboard.html", {**data, "user": user, "csrf": request.cookies.get("admin_csrf", "")})


@app.get("/admin/dashboard.json")
def dashboard_json(request: Request, db: Session = Depends(get_db)):
    admin_context(request, db)
    data = dashboard_data(db, current_event(db))
    return {
        "event": data["event"].name if data["event"] else None,
        "expected": data["expected"], "present": data["present"], "late": data["late"],
        "remaining": data["remaining"], "rate": data["rate"],
        "recent": [{"name": s.full_name, "number": s.student_number, "time": local_time(a.time_in, "%I:%M:%S %p"), "status": a.status.title()} for a, s in data["recent"]],
        "groups": [{"name": name, "count": count} for name, count in data["groups"]],
        "server_time": local_now().strftime("%I:%M:%S %p"),
    }


@app.get("/admin/events", response_class=HTMLResponse)
def events_page(request: Request, db: Session = Depends(get_db)):
    session, user = admin_context(request, db, "event_admin")
    events = db.scalars(select(Event).order_by(Event.event_date.desc())).all()
    return templates.TemplateResponse(request, "events.html", {"events": events, "user": user, "csrf": request.cookies.get("admin_csrf", "")})


@app.post("/admin/events")
def create_event_route(
    request: Request, name: str = Form(...), venue: str = Form(...), event_date: date = Form(...),
    attendance_open: str = Form(...), event_start: str = Form(...), late_after: str = Form(...),
    attendance_close: str = Form(...), event_code: str = Form(...), assign_all: bool = Form(False),
    csrf: str = Form(...), db: Session = Depends(get_db),
):
    session, user = admin_context(request, db, "event_admin")
    check_admin_csrf(session, csrf)
    code = event_code.strip()
    if len(code) < 6 or not code.isdigit():
        raise HTTPException(400, "Event code must be at least 6 digits")
    event = Event(
        name=name.strip(), venue=venue.strip(), event_date=event_date,
        attendance_open=to_utc_naive(attendance_open), event_start=to_utc_naive(event_start),
        late_after=to_utc_naive(late_after), attendance_close=to_utc_naive(attendance_close),
        created_by=user.id,
    )
    if not (event.attendance_open <= event.event_start <= event.late_after <= event.attendance_close):
        raise HTTPException(400, "Event times must be in opening, start, late, closing order")
    db.add(event)
    db.flush()
    db.add(EventCode(event_id=event.id, code_hash=digest(code), valid_from=event.attendance_open, valid_until=event.attendance_close))
    if assign_all:
        db.add_all(EventParticipant(event_id=event.id, student_id=id_) for id_ in db.scalars(select(Student.id).where(Student.status == "active")))
    audit(db, "event_created", "success", event_id=event.id, admin_user_id=user.id, ip=client_ip(request), details={"assigned_all": assign_all})
    db.commit()
    return RedirectResponse("/admin/events", status_code=303)


@app.post("/admin/events/{event_id}/assign-all")
def assign_all(event_id: int, request: Request, csrf: str = Form(...), db: Session = Depends(get_db)):
    session, user = admin_context(request, db, "event_admin")
    check_admin_csrf(session, csrf)
    existing = set(db.scalars(select(EventParticipant.student_id).where(EventParticipant.event_id == event_id)))
    db.add_all(EventParticipant(event_id=event_id, student_id=id_) for id_ in db.scalars(select(Student.id).where(Student.status == "active")) if id_ not in existing)
    audit(db, "event_participants_assigned", "success", event_id=event_id, admin_user_id=user.id, details={"mode": "all_active"})
    db.commit()
    return RedirectResponse("/admin/events", status_code=303)


@app.post("/admin/events/{event_id}/rotate-code")
def rotate_event_code(event_id: int, request: Request, event_code: str = Form(...), csrf: str = Form(...), db: Session = Depends(get_db)):
    session, user = admin_context(request, db, "event_admin")
    check_admin_csrf(session, csrf)
    code = event_code.strip()
    if len(code) < 6 or not code.isdigit():
        raise HTTPException(400, "Event code must be at least 6 digits")
    event = db.get(Event, event_id)
    if not event or event.status != "active":
        raise HTTPException(404, "Active event not found")
    now = utcnow()
    for current in db.scalars(select(EventCode).where(EventCode.event_id == event_id, EventCode.enabled.is_(True))):
        current.valid_until = min(current.valid_until, now)
        current.enabled = False
    db.add(EventCode(event_id=event_id, code_hash=digest(code), valid_from=now, valid_until=event.attendance_close))
    audit(db, "event_code_changed", "success", event_id=event_id, admin_user_id=user.id, ip=client_ip(request))
    db.commit()
    return RedirectResponse("/admin/events", status_code=303)


@app.post("/admin/events/{event_id}/close")
def close_event(event_id: int, request: Request, csrf: str = Form(...), db: Session = Depends(get_db)):
    session, user = admin_context(request, db, "event_admin")
    check_admin_csrf(session, csrf)
    event = db.get(Event, event_id)
    if not event:
        raise HTTPException(404, "Event not found")
    event.status = "closed"
    for code in db.scalars(select(EventCode).where(EventCode.event_id == event_id, EventCode.enabled.is_(True))):
        code.enabled = False
    audit(db, "event_closed", "success", event_id=event_id, admin_user_id=user.id, ip=client_ip(request))
    db.commit()
    return RedirectResponse("/admin/events", status_code=303)


@app.get("/admin/students", response_class=HTMLResponse)
def students_page(request: Request, q: str = "", db: Session = Depends(get_db)):
    session, user = admin_context(request, db, "attendance_staff")
    statement = select(Student).order_by(Student.last_name, Student.first_name).limit(100)
    if q.strip():
        term = f"%{q.strip()}%"
        statement = statement.where(or_(Student.student_number.ilike(term), Student.first_name.ilike(term), Student.last_name.ilike(term), Student.program.ilike(term), Student.section.ilike(term)))
    students = db.scalars(statement).all()
    return templates.TemplateResponse(request, "students.html", {"students": students, "q": q, "user": user, "csrf": request.cookies.get("admin_csrf", ""), "event": current_event(db)})


@app.post("/admin/students/import")
async def import_students(request: Request, roster: UploadFile = File(...), csrf: str = Form(...), db: Session = Depends(get_db)):
    session, user = admin_context(request, db, "event_admin")
    check_admin_csrf(session, csrf)
    content = (await roster.read()).decode("utf-8-sig")
    reader = csv.DictReader(io.StringIO(content))
    required = {"student_number", "first_name", "last_name", "program", "year_level", "section", "pin"}
    if not reader.fieldnames or not required.issubset(reader.fieldnames):
        raise HTTPException(400, f"CSV requires columns: {', '.join(sorted(required))}")
    count = 0
    for row in reader:
        if db.scalar(select(Student.id).where(Student.student_number == row["student_number"].strip())):
            continue
        pin = row["pin"].strip()
        if len(pin) < 6 or not pin.isdigit():
            raise HTTPException(400, f"PIN for {row['student_number']} must be at least 6 digits")
        db.add(Student(
            student_number=row["student_number"].strip(), first_name=row["first_name"].strip(),
            middle_name=row.get("middle_name", "").strip(), last_name=row["last_name"].strip(),
            program=row["program"].strip(), year_level=row["year_level"].strip(), section=row["section"].strip(),
            attendance_pin_hash=hash_password(pin),
        ))
        count += 1
    audit(db, "student_import", "success", admin_user_id=user.id, ip=client_ip(request), details={"created": count})
    db.commit()
    return RedirectResponse("/admin/students", status_code=303)


@app.post("/admin/students/{student_id}/regenerate-pin", response_class=HTMLResponse)
def regenerate_pin(student_id: int, request: Request, csrf: str = Form(...), db: Session = Depends(get_db)):
    session, user = admin_context(request, db, "event_admin")
    check_admin_csrf(session, csrf)
    student = db.get(Student, student_id)
    if not student:
        raise HTTPException(404, "Student not found")
    pin = f"{secrets.randbelow(1_000_000):06d}"
    student.attendance_pin_hash = hash_password(pin)
    audit(db, "student_pin_regenerated", "success", student_id=student.id, admin_user_id=user.id, ip=client_ip(request))
    db.commit()
    return templates.TemplateResponse(request, "pin_result.html", {"student": student, "pin": pin, "user": user, "csrf": request.cookies.get("admin_csrf", "")})


@app.post("/admin/manual-attendance")
def manual_attendance(request: Request, student_id: int = Form(...), event_id: int = Form(...),
                      status: str = Form(...), reason: str = Form(...), csrf: str = Form(...), db: Session = Depends(get_db)):
    session, user = admin_context(request, db, "attendance_staff")
    check_admin_csrf(session, csrf)
    if status not in {"present", "late", "excused", "incomplete"} or len(reason.strip()) < 5:
        raise HTTPException(400, "A valid status and meaningful reason are required")
    attendance = db.scalar(select(Attendance).where(Attendance.event_id == event_id, Attendance.student_id == student_id))
    old = attendance.status if attendance else None
    if attendance:
        attendance.status, attendance.method, attendance.manual_reason = status, "manual", reason.strip()
    else:
        attendance = Attendance(event_id=event_id, student_id=student_id, time_in=utcnow(), status=status, method="manual", manual_reason=reason.strip())
        db.add(attendance)
    audit(db, "manual_attendance", "success", event_id=event_id, student_id=student_id, admin_user_id=user.id,
          ip=client_ip(request), details={"previous_status": old, "new_status": status, "reason": reason.strip()})
    db.commit()
    return RedirectResponse(f"/admin/students?q={student_id}", status_code=303)


def report_rows(db: Session, event_id: int):
    return db.execute(select(Student, Attendance).join(EventParticipant, EventParticipant.student_id == Student.id).outerjoin(
        Attendance, (Attendance.student_id == Student.id) & (Attendance.event_id == event_id)
    ).where(EventParticipant.event_id == event_id).order_by(Student.last_name, Student.first_name)).all()


@app.get("/admin/events/{event_id}/report.csv")
def csv_report(event_id: int, request: Request, db: Session = Depends(get_db)):
    session, user = admin_context(request, db)
    output = io.StringIO(newline="")
    writer = csv.writer(output)
    writer.writerow(["Student Number", "Name", "Program", "Year Level", "Section", "Time In", "Status", "Method"])
    for student, attendance in report_rows(db, event_id):
        writer.writerow([student.student_number, student.full_name, student.program, student.year_level, student.section,
                         local_time(attendance.time_in) if attendance else "", attendance.status.title() if attendance else "Absent",
                         attendance.method.title() if attendance else ""])
    audit(db, "report_exported", "success", event_id=event_id, admin_user_id=user.id, details={"format": "csv"})
    db.commit()
    return Response(output.getvalue(), media_type="text/csv", headers={"Content-Disposition": f'attachment; filename="event-{event_id}-attendance.csv"'})


@app.get("/admin/events/{event_id}/report.pdf")
def pdf_report(event_id: int, request: Request, db: Session = Depends(get_db)):
    session, user = admin_context(request, db)
    from reportlab.lib import colors
    from reportlab.lib.pagesizes import A4, landscape
    from reportlab.lib.styles import getSampleStyleSheet
    from reportlab.lib.units import mm
    from reportlab.platypus import Paragraph, SimpleDocTemplate, Spacer, Table, TableStyle
    event = db.get(Event, event_id)
    if not event:
        raise HTTPException(404, "Event not found")
    buffer = io.BytesIO()
    doc = SimpleDocTemplate(buffer, pagesize=landscape(A4), rightMargin=12 * mm, leftMargin=12 * mm, topMargin=12 * mm, bottomMargin=12 * mm)
    styles = getSampleStyleSheet()
    story = [Paragraph(event.name, styles["Title"]), Paragraph(f"{event.venue} - {event.event_date.isoformat()}", styles["Normal"]), Spacer(1, 6 * mm)]
    rows = [["Student Number", "Name", "Program", "Year", "Section", "Time In", "Status", "Method"]]
    for student, attendance in report_rows(db, event_id):
        rows.append([student.student_number, student.full_name, student.program, student.year_level, student.section,
                     local_time(attendance.time_in, "%I:%M %p") if attendance else "-", attendance.status.title() if attendance else "Absent",
                     attendance.method.title() if attendance else "-"])
    table = Table(rows, repeatRows=1, colWidths=[28*mm, 48*mm, 25*mm, 15*mm, 20*mm, 25*mm, 22*mm, 24*mm])
    table.setStyle(TableStyle([
        ("BACKGROUND", (0, 0), (-1, 0), colors.HexColor("#123B5D")), ("TEXTCOLOR", (0, 0), (-1, 0), colors.white),
        ("FONTNAME", (0, 0), (-1, 0), "Helvetica-Bold"), ("FONTSIZE", (0, 0), (-1, -1), 8),
        ("GRID", (0, 0), (-1, -1), .25, colors.HexColor("#B8C3CC")), ("VALIGN", (0, 0), (-1, -1), "TOP"),
        ("ROWBACKGROUNDS", (0, 1), (-1, -1), [colors.white, colors.HexColor("#F2F6F8")]),
    ]))
    story.append(table)
    def footer(canvas, document):
        canvas.saveState()
        canvas.setFont("Helvetica", 8)
        canvas.setFillColor(colors.HexColor("#566773"))
        canvas.drawString(12 * mm, 7 * mm, f"Generated locally {local_now().strftime('%Y-%m-%d %I:%M %p')}")
        canvas.drawRightString(landscape(A4)[0] - 12 * mm, 7 * mm, f"Page {document.page}")
        canvas.restoreState()
    doc.build(story, onFirstPage=footer, onLaterPages=footer)
    audit(db, "report_exported", "success", event_id=event_id, admin_user_id=user.id, details={"format": "pdf"})
    db.commit()
    return Response(buffer.getvalue(), media_type="application/pdf", headers={"Content-Disposition": f'attachment; filename="event-{event_id}-attendance.pdf"'})


@app.post("/admin/backup")
def backup(request: Request, csrf: str = Form(...), db: Session = Depends(get_db)):
    session, user = admin_context(request, db, "event_admin")
    check_admin_csrf(session, csrf)
    create_backup(db, admin_user_id=user.id, reason="manual")
    audit(db, "backup_created", "success", admin_user_id=user.id, ip=client_ip(request))
    db.commit()
    return RedirectResponse("/admin", status_code=303)


@app.get("/admin/sessions", response_class=HTMLResponse)
def sessions_page(request: Request, db: Session = Depends(get_db)):
    session, user = admin_context(request, db, "event_admin")
    rows = db.execute(select(AttendanceSession, Student, Event).join(Student, AttendanceSession.student_id == Student.id).join(Event).where(
        AttendanceSession.used.is_(True)
    ).order_by(AttendanceSession.submitted_at.desc()).limit(200)).all()
    return templates.TemplateResponse(request, "sessions.html", {"rows": rows, "user": user, "csrf": request.cookies.get("admin_csrf", "")})


@app.post("/admin/sessions/{session_id}/override")
def override_session(session_id: int, request: Request, reason: str = Form(...), csrf: str = Form(...), db: Session = Depends(get_db)):
    login, user = admin_context(request, db, "event_admin")
    check_admin_csrf(login, csrf)
    if len(reason.strip()) < 8:
        raise HTTPException(400, "A specific override reason is required")
    attendance_session = db.get(AttendanceSession, session_id)
    if not attendance_session or not attendance_session.used:
        raise HTTPException(404, "Used attendance session not found")
    attendance_session.override_allowed = True
    audit(db, "device_session_override", "success", event_id=attendance_session.event_id,
          student_id=attendance_session.student_id, session_id=attendance_session.id, admin_user_id=user.id,
          ip=client_ip(request), details={"reason": reason.strip()})
    db.commit()
    return RedirectResponse("/admin/sessions", status_code=303)


@app.get("/admin/users", response_class=HTMLResponse)
def users_page(request: Request, db: Session = Depends(get_db)):
    session, user = admin_context(request, db, "super_admin")
    users = db.scalars(select(AdminUser).order_by(AdminUser.username)).all()
    return templates.TemplateResponse(request, "users.html", {"users": users, "user": user, "csrf": request.cookies.get("admin_csrf", "")})


@app.post("/admin/users")
def create_user(request: Request, username: str = Form(...), full_name: str = Form(...), role: str = Form(...),
                password: str = Form(...), csrf: str = Form(...), db: Session = Depends(get_db)):
    session, user = admin_context(request, db, "super_admin")
    check_admin_csrf(session, csrf)
    if role not in {"viewer", "attendance_staff", "event_admin", "super_admin"}:
        raise HTTPException(400, "Invalid role")
    if len(password) < 12:
        raise HTTPException(400, "Admin passwords must contain at least 12 characters")
    if db.scalar(select(AdminUser.id).where(AdminUser.username == username.strip())):
        raise HTTPException(409, "Username already exists")
    created = AdminUser(username=username.strip(), full_name=full_name.strip(), role=role, password_hash=hash_password(password))
    db.add(created)
    db.flush()
    audit(db, "admin_user_created", "success", admin_user_id=user.id, details={"created_user_id": created.id, "role": role})
    db.commit()
    return RedirectResponse("/admin/users", status_code=303)


@app.get("/admin/audit", response_class=HTMLResponse)
def audit_page(request: Request, db: Session = Depends(get_db)):
    session, user = admin_context(request, db, "super_admin")
    logs = db.scalars(select(AuditLog).order_by(AuditLog.timestamp.desc()).limit(300)).all()
    return templates.TemplateResponse(request, "audit.html", {"logs": logs, "user": user, "csrf": request.cookies.get("admin_csrf", "")})

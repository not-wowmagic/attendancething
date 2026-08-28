"""End-to-end check against a running local server."""
from __future__ import annotations

import argparse
from pathlib import Path

import httpx


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--base-url", default="http://127.0.0.1:8000")
    parser.add_argument("--output", type=Path, default=Path("output/pdf/demo-attendance-report.pdf"))
    args = parser.parse_args()
    with httpx.Client(base_url=args.base_url, follow_redirects=True, timeout=20) as client:
        assert client.get("/health").json()["status"] == "ok"
        public = client.get("/")
        assert public.status_code == 200 and "Demo General Assembly" in public.text
        login = client.post("/admin/login", data={"username": "admin", "password": "ChangeMeNow!2026"})
        assert login.status_code == 200 and "Attendance dashboard" in login.text
        dashboard = client.get("/admin/dashboard.json").json()
        assert dashboard["expected"] == 1000
        assert client.get("/admin/events").status_code == 200
        assert client.get("/admin/students?q=2026000001").status_code == 200
        assert client.get("/admin/sessions").status_code == 200
        assert client.get("/admin/users").status_code == 200
        assert client.get("/admin/audit").status_code == 200
        csrf = client.cookies["admin_csrf"]
        backup = client.post("/admin/backup", data={"csrf": csrf})
        assert backup.status_code == 200
        pdf = client.get("/admin/events/1/report.pdf")
        assert pdf.status_code == 200 and pdf.content.startswith(b"%PDF")
        args.output.parent.mkdir(parents=True, exist_ok=True)
        args.output.write_bytes(pdf.content)
        print(f"dashboard_expected={dashboard['expected']} pdf_bytes={len(pdf.content)} output={args.output}")


if __name__ == "__main__":
    main()

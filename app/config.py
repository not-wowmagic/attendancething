from __future__ import annotations

import os
from dataclasses import dataclass
from pathlib import Path
from zoneinfo import ZoneInfo


ROOT = Path(__file__).resolve().parent.parent


@dataclass(frozen=True)
class Settings:
    database_url: str = os.getenv("ATTENDANCE_DATABASE_URL", f"sqlite:///{ROOT / 'data' / 'attendance.db'}")
    secret_key: str = os.getenv("ATTENDANCE_SECRET_KEY", "development-only-change-this-secret-key")
    timezone_name: str = os.getenv("ATTENDANCE_TIMEZONE", "Asia/Manila")
    secure_cookies: bool = os.getenv("ATTENDANCE_SECURE_COOKIES", "false").lower() == "true"
    session_retention_days: int = int(os.getenv("ATTENDANCE_SESSION_RETENTION_DAYS", "30"))

    @property
    def timezone(self) -> ZoneInfo:
        return ZoneInfo(self.timezone_name)


settings = Settings()


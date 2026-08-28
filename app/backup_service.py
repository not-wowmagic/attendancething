from __future__ import annotations

import sqlite3
from datetime import datetime
from pathlib import Path

from sqlalchemy.orm import Session

from .config import ROOT
from .models import BackupRecord


def create_backup(db: Session, *, admin_user_id: int | None, reason: str) -> Path:
    source = ROOT / "data" / "attendance.db"
    if not source.exists():
        raise FileNotFoundError("SQLite database does not exist")
    now = datetime.now()
    target_dir = ROOT / "backups" / now.strftime("%Y-%m-%d")
    target_dir.mkdir(parents=True, exist_ok=True)
    target = target_dir / now.strftime("%H%M%S.db")
    with sqlite3.connect(source) as src, sqlite3.connect(target) as dst:
        src.backup(dst)
    db.add(BackupRecord(filename=str(target.relative_to(ROOT)), created_by=admin_user_id, reason=reason))
    db.commit()
    return target


"""Restore a verified SQLite backup while the web server is stopped."""
from __future__ import annotations

import argparse
import shutil
import sqlite3
from datetime import datetime
from pathlib import Path

from app.config import ROOT


def main() -> None:
    parser = argparse.ArgumentParser(description="Restore a local attendance backup. Stop Uvicorn first.")
    parser.add_argument("backup", type=Path)
    parser.add_argument("--confirm", action="store_true", help="Required safety acknowledgement")
    args = parser.parse_args()
    backup = args.backup.resolve()
    backups_root = ROOT.joinpath("backups").resolve()
    if not args.confirm:
        raise SystemExit("Refusing restore without --confirm")
    if not backup.is_file() or backups_root not in backup.parents:
        raise SystemExit(f"Backup must be an existing file inside {backups_root}")
    with sqlite3.connect(f"file:{backup.as_posix()}?mode=ro", uri=True) as candidate:
        if candidate.execute("PRAGMA integrity_check").fetchone()[0] != "ok":
            raise SystemExit("Backup failed SQLite integrity check")
    target = ROOT / "data" / "attendance.db"
    if target.exists():
        safety = backups_root / "pre-restore" / f"{datetime.now():%Y%m%d-%H%M%S}.db"
        safety.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(target, safety)
        print(f"Current database preserved at {safety}")
    shutil.copy2(backup, target)
    print(f"Restored {backup} to {target}")


if __name__ == "__main__":
    main()


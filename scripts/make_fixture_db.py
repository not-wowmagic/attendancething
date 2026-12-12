"""Generate a synthetic Python-shaped fixture DB for Go migration tests.

Usage: python scripts/make_fixture_db.py <output-path>

Builds a demo-data-only DB via tests.seed_copy.build_seed_db (SQLAlchemy
create_all of the current Python models + seed rows). Never a real or
production DB, never real secrets. Go tests read the path from
ATTENDANCE_FIXTURE_DB and always copy it to a tmp dir before use.
"""
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))

from tests.seed_copy import build_seed_db  # noqa: E402


def main() -> int:
    if len(sys.argv) != 2:
        print("usage: python scripts/make_fixture_db.py <output-path>", file=sys.stderr)
        return 2
    out = Path(sys.argv[1])
    out.parent.mkdir(parents=True, exist_ok=True)
    build_seed_db(out)
    print(out)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

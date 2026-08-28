from app.backup_service import create_backup
from app.database import init_db, session_scope


if __name__ == "__main__":
    init_db()
    with session_scope() as db:
        path = create_backup(db, admin_user_id=None, reason="scheduled")
    print(path)


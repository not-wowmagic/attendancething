package repo

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"attendancething/internal/db"
)

// AdminUser mirrors app/models.py AdminUser. PasswordHash is stored here;
// hashing/verification is PR-04.
type AdminUser struct {
	ID           int64
	Username     string
	PasswordHash string
	FullName     string
	Role         string
	Active       bool
	CreatedAt    time.Time
}

const adminUserCols = "id, username, password_hash, full_name, role, active, created_at"

func scanAdminUser(row interface{ Scan(...any) error }) (AdminUser, error) {
	var u AdminUser
	var active int
	var createdS string
	if err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.FullName, &u.Role, &active, &createdS); err != nil {
		return AdminUser{}, opErr("scan admin user", err)
	}
	u.Active = active != 0
	var err error
	if u.CreatedAt, err = db.ParseTime(createdS); err != nil {
		return AdminUser{}, opErr("scan admin user", err)
	}
	return u, nil
}

// CreateAdminUser inserts a user. Python parity: role defaults "viewer" and
// active always starts true (the Python column default; no create path sets
// it false — deactivation goes through UpdateAdminUser).
func (s *Store) CreateAdminUser(ctx context.Context, u AdminUser) (int64, error) {
	if u.Role == "" {
		u.Role = "viewer"
	}
	res, err := s.exec(ctx, `INSERT INTO admin_users (username, password_hash, full_name, role, active, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		u.Username, u.PasswordHash, u.FullName, u.Role, boolArg(true), timeArg(u.CreatedAt))
	if err != nil {
		return 0, wrap("create admin user", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("create admin user: %w", err)
	}
	return id, nil
}

// GetAdminUserByID returns sql.ErrNoRows when absent.
func (s *Store) GetAdminUserByID(ctx context.Context, id int64) (AdminUser, error) {
	row := s.sqldb.QueryRowContext(ctx, "SELECT "+adminUserCols+" FROM admin_users WHERE id = ?", id)
	return scanAdminUser(row)
}

// GetAdminUserByUsername mirrors the login lookup.
func (s *Store) GetAdminUserByUsername(ctx context.Context, username string) (AdminUser, error) {
	row := s.sqldb.QueryRowContext(ctx, "SELECT "+adminUserCols+" FROM admin_users WHERE username = ?", username)
	return scanAdminUser(row)
}

// UpdateAdminUser writes mutable fields (not created_at).
func (s *Store) UpdateAdminUser(ctx context.Context, u AdminUser) error {
	res, err := s.exec(ctx, `UPDATE admin_users SET username=?, password_hash=?, full_name=?,
		role=?, active=? WHERE id=?`,
		u.Username, u.PasswordHash, u.FullName, u.Role, boolArg(u.Active), u.ID)
	if err != nil {
		return wrap("update admin user", err)
	}
	n, err := rowsAffected(res)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetAdminUserActive flips only the active flag (toggle data access).
// The guarded toggle path uses this instead of a full-row update so a
// concurrent password reset or role change can never be reverted by a
// stale snapshot (sol-loop R1 S3).
func (s *Store) SetAdminUserActive(ctx context.Context, id int64, active bool) error {
	res, err := s.exec(ctx, "UPDATE admin_users SET active=? WHERE id=?", boolArg(active), id)
	if err != nil {
		return wrap("set admin user active", err)
	}
	n, err := rowsAffected(res)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetAdminUserPasswordHash replaces the stored hash (PR-04 computes it).
func (s *Store) SetAdminUserPasswordHash(ctx context.Context, id int64, hash string) error {
	res, err := s.exec(ctx, "UPDATE admin_users SET password_hash=? WHERE id=?", hash, id)
	if err != nil {
		return wrap("set admin password hash", err)
	}
	n, err := rowsAffected(res)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ListAdminUsers mirrors GET /admin/users ordering (username).
func (s *Store) ListAdminUsers(ctx context.Context) ([]AdminUser, error) {
	rows, err := s.sqldb.QueryContext(ctx, "SELECT "+adminUserCols+" FROM admin_users ORDER BY username")
	if err != nil {
		return nil, fmt.Errorf("list admin users: %w", err)
	}
	defer rows.Close()
	var out []AdminUser
	for rows.Next() {
		u, err := scanAdminUser(rows)
		if err != nil {
			return nil, opErr("list admin users", err)
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// ListAdminUsersPage returns one page of users (username order) plus the
// unpaginated total.
func (s *Store) ListAdminUsersPage(ctx context.Context, limit, offset int) ([]AdminUser, int, error) {
	var total int
	if err := s.sqldb.QueryRowContext(ctx, "SELECT COUNT(*) FROM admin_users").Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count admin users: %w", err)
	}
	if limit <= 0 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.sqldb.QueryContext(ctx,
		"SELECT "+adminUserCols+" FROM admin_users ORDER BY username, id LIMIT ? OFFSET ?", limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list admin users page: %w", err)
	}
	defer rows.Close()
	var out []AdminUser
	for rows.Next() {
		u, err := scanAdminUser(rows)
		if err != nil {
			return nil, 0, opErr("list admin users page", err)
		}
		out = append(out, u)
	}
	return out, total, rows.Err()
}

// CountActiveSuperAdmins counts active super_admin accounts (the
// last-super-admin deactivation guard).
func (s *Store) CountActiveSuperAdmins(ctx context.Context) (int, error) {
	var n int
	err := s.sqldb.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM admin_users WHERE role = 'super_admin' AND active = 1").Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count active super admins: %w", err)
	}
	return n, nil
}

// --- Login sessions ---------------------------------------------------------

// LoginSession mirrors app/models.py LoginSession. Token/CSRF are stored as
// hashes supplied by the caller (PR-04 mints and hashes).
type LoginSession struct {
	ID            int64
	TokenHash     string
	CSRFTokenHash string
	AdminUserID   int64
	ExpiresAt     time.Time
	CreatedAt     time.Time
}

const loginSessionCols = "id, token_hash, csrf_token_hash, admin_user_id, expires_at, created_at"

func scanLoginSession(row interface{ Scan(...any) error }) (LoginSession, error) {
	var ls LoginSession
	var expS, createdS string
	if err := row.Scan(&ls.ID, &ls.TokenHash, &ls.CSRFTokenHash, &ls.AdminUserID, &expS, &createdS); err != nil {
		return LoginSession{}, opErr("scan login session", err)
	}
	var err error
	if ls.ExpiresAt, err = db.ParseTime(expS); err != nil {
		return LoginSession{}, opErr("scan login session", err)
	}
	if ls.CreatedAt, err = db.ParseTime(createdS); err != nil {
		return LoginSession{}, opErr("scan login session", err)
	}
	return ls, nil
}

// CreateLoginSession inserts a session row.
func (s *Store) CreateLoginSession(ctx context.Context, ls LoginSession) (int64, error) {
	res, err := s.exec(ctx, `INSERT INTO login_sessions (token_hash, csrf_token_hash, admin_user_id, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?)`,
		ls.TokenHash, ls.CSRFTokenHash, ls.AdminUserID,
		db.FormatTime(ls.ExpiresAt), timeArg(ls.CreatedAt))
	if err != nil {
		return 0, wrap("create login session", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("create login session: %w", err)
	}
	return id, nil
}

// GetLoginSessionByTokenHash mirrors get_admin_session: unexpired only
// (expires_at > now), with `now` injected for tests.
func (s *Store) GetLoginSessionByTokenHash(ctx context.Context, tokenHash string, now time.Time) (LoginSession, error) {
	row := s.sqldb.QueryRowContext(ctx, "SELECT "+loginSessionCols+
		" FROM login_sessions WHERE token_hash = ? AND expires_at > ?",
		tokenHash, db.FormatTime(now))
	return scanLoginSession(row)
}

// DeleteLoginSession removes a session (logout data access).
func (s *Store) DeleteLoginSession(ctx context.Context, id int64) error {
	res, err := s.exec(ctx, "DELETE FROM login_sessions WHERE id = ?", id)
	if err != nil {
		return wrap("delete login session", err)
	}
	n, err := rowsAffected(res)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteLoginSessionsForUser removes every login session of a user except
// keepSessionID (pass 0 to remove all). Used after password changes/resets
// and deactivation so stale sessions cannot survive a credential change.
func (s *Store) DeleteLoginSessionsForUser(ctx context.Context, userID, keepSessionID int64) (int64, error) {
	var res sql.Result
	var err error
	if keepSessionID > 0 {
		res, err = s.exec(ctx, "DELETE FROM login_sessions WHERE admin_user_id = ? AND id <> ?", userID, keepSessionID)
	} else {
		res, err = s.exec(ctx, "DELETE FROM login_sessions WHERE admin_user_id = ?", userID)
	}
	if err != nil {
		return 0, wrap("delete login sessions for user", err)
	}
	return res.RowsAffected()
}

// DeleteExpiredLoginSessions removes sessions expired at or before now.
func (s *Store) DeleteExpiredLoginSessions(ctx context.Context, now time.Time) (int64, error) {
	res, err := s.exec(ctx, "DELETE FROM login_sessions WHERE expires_at <= ?", db.FormatTime(now))
	if err != nil {
		return 0, wrap("delete expired login sessions", err)
	}
	return res.RowsAffected()
}

// --- Audit ------------------------------------------------------------------

// AuditLog mirrors app/models.py AuditLog.
type AuditLog struct {
	ID           int64
	Timestamp    time.Time
	AdminUserID  *int64
	StudentID    *int64
	EventID      *int64
	SessionID    *int64
	IPAddress    string
	Action       string
	Result       string
	MetadataJSON string
}

const auditCols = `id, timestamp, admin_user_id, student_id, event_id, session_id,
	ip_address, action, result, metadata_json`

func scanAudit(row interface{ Scan(...any) error }) (AuditLog, error) {
	var a AuditLog
	var tsS string
	var adminID, studentID, eventID, sessionID sql.NullInt64
	if err := row.Scan(&a.ID, &tsS, &adminID, &studentID, &eventID, &sessionID,
		&a.IPAddress, &a.Action, &a.Result, &a.MetadataJSON); err != nil {
		return AuditLog{}, opErr("scan audit log", err)
	}
	var err error
	if a.Timestamp, err = db.ParseTime(tsS); err != nil {
		return AuditLog{}, opErr("scan audit log", err)
	}
	if adminID.Valid {
		v := adminID.Int64
		a.AdminUserID = &v
	}
	if studentID.Valid {
		v := studentID.Int64
		a.StudentID = &v
	}
	if eventID.Valid {
		v := eventID.Int64
		a.EventID = &v
	}
	if sessionID.Valid {
		v := sessionID.Int64
		a.SessionID = &v
	}
	return a, nil
}

// AppendAudit inserts one audit row (metadata_json defaults "{}" like Python).
func (s *Store) AppendAudit(ctx context.Context, a AuditLog) (int64, error) {
	if a.MetadataJSON == "" {
		a.MetadataJSON = "{}"
	}
	res, err := s.exec(ctx, `INSERT INTO audit_logs (timestamp, admin_user_id, student_id,
		event_id, session_id, ip_address, action, result, metadata_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		timeArg(a.Timestamp), idPtrArg(a.AdminUserID), idPtrArg(a.StudentID),
		idPtrArg(a.EventID), idPtrArg(a.SessionID), a.IPAddress, a.Action, a.Result, a.MetadataJSON)
	if err != nil {
		return 0, wrap("append audit", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("append audit: %w", err)
	}
	return id, nil
}

// AuditFilter filters ListAudit/SearchAuditPage; empty strings and nil
// ids mean "any". From is inclusive and UntilExclusive is exclusive; the
// HTTP layer converts configured-zone date inputs into these UTC bounds
// (date-to becomes next-day start, exclusive).
type AuditFilter struct {
	Action         string
	Result         string
	AdminUserID    *int64
	EventID        *int64
	StudentID      *int64
	From           *time.Time
	UntilExclusive *time.Time
}

func auditWhere(f AuditFilter) (string, []any) {
	var conds []string
	args := []any{}
	if f.Action != "" {
		conds = append(conds, "action = ?")
		args = append(args, f.Action)
	}
	if f.Result != "" {
		conds = append(conds, "result = ?")
		args = append(args, f.Result)
	}
	if f.AdminUserID != nil {
		conds = append(conds, "admin_user_id = ?")
		args = append(args, *f.AdminUserID)
	}
	if f.EventID != nil {
		conds = append(conds, "event_id = ?")
		args = append(args, *f.EventID)
	}
	if f.StudentID != nil {
		conds = append(conds, "student_id = ?")
		args = append(args, *f.StudentID)
	}
	if f.From != nil {
		conds = append(conds, "timestamp >= ?")
		args = append(args, db.FormatTime(*f.From))
	}
	if f.UntilExclusive != nil {
		conds = append(conds, "timestamp < ?")
		args = append(args, db.FormatTime(*f.UntilExclusive))
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	return where, args
}

// ListAudit returns rows newest-first (Python /admin/audit order) with
// optional exact-match filters and limit/offset pagination. limit<=0 means
// unlimited (offset still applies via LIMIT -1).
func (s *Store) ListAudit(ctx context.Context, f AuditFilter, limit, offset int) ([]AuditLog, error) {
	where, args := auditWhere(f)
	query := "SELECT " + auditCols + " FROM audit_logs" + where
	query += " ORDER BY timestamp DESC, id DESC"
	switch {
	case limit > 0:
		query += " LIMIT ?"
		args = append(args, limit)
		if offset > 0 {
			query += " OFFSET ?"
			args = append(args, offset)
		}
	case offset > 0:
		// SQLite: LIMIT -1 means unlimited, required for OFFSET alone.
		query += " LIMIT -1 OFFSET ?"
		args = append(args, offset)
	}
	rows, err := s.sqldb.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list audit: %w", err)
	}
	defer rows.Close()
	var out []AuditLog
	for rows.Next() {
		a, err := scanAudit(rows)
		if err != nil {
			return nil, opErr("list audit", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// SearchAuditPage returns one page of audit rows (newest first) plus the
// unpaginated total for the same filter set.
func (s *Store) SearchAuditPage(ctx context.Context, f AuditFilter, limit, offset int) ([]AuditLog, int, error) {
	where, args := auditWhere(f)
	var total int
	if err := s.sqldb.QueryRowContext(ctx, "SELECT COUNT(*) FROM audit_logs"+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count audit: %w", err)
	}
	if limit <= 0 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.sqldb.QueryContext(ctx,
		"SELECT "+auditCols+" FROM audit_logs"+where+" ORDER BY timestamp DESC, id DESC LIMIT ? OFFSET ?",
		append(args, limit, offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("search audit: %w", err)
	}
	defer rows.Close()
	var out []AuditLog
	for rows.Next() {
		a, err := scanAudit(rows)
		if err != nil {
			return nil, 0, opErr("search audit", err)
		}
		out = append(out, a)
	}
	return out, total, rows.Err()
}

// DistinctAuditActions returns every audit action present, sorted (filter
// dropdown source for the audit page).
func (s *Store) DistinctAuditActions(ctx context.Context) ([]string, error) {
	return s.distinctAuditColumn(ctx, "action")
}

// DistinctAuditResults returns every audit result present, sorted.
func (s *Store) DistinctAuditResults(ctx context.Context) ([]string, error) {
	return s.distinctAuditColumn(ctx, "result")
}

func (s *Store) distinctAuditColumn(ctx context.Context, column string) ([]string, error) {
	rows, err := s.sqldb.QueryContext(ctx, "SELECT DISTINCT "+column+" FROM audit_logs ORDER BY "+column)
	if err != nil {
		return nil, fmt.Errorf("distinct audit %s: %w", column, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, opErr("distinct audit "+column, err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// --- Backups ----------------------------------------------------------------

// BackupRecord mirrors app/models.py BackupRecord. File copying itself is
// PR-13/backup-service work; this is the record data access.
type BackupRecord struct {
	ID        int64
	Filename  string
	CreatedAt time.Time
	CreatedBy *int64
	Reason    string
}

const backupCols = "id, filename, created_at, created_by, reason"

func scanBackup(row interface{ Scan(...any) error }) (BackupRecord, error) {
	var b BackupRecord
	var createdS string
	var createdBy sql.NullInt64
	if err := row.Scan(&b.ID, &b.Filename, &createdS, &createdBy, &b.Reason); err != nil {
		return BackupRecord{}, opErr("scan backup record", err)
	}
	var err error
	if b.CreatedAt, err = db.ParseTime(createdS); err != nil {
		return BackupRecord{}, opErr("scan backup record", err)
	}
	if createdBy.Valid {
		v := createdBy.Int64
		b.CreatedBy = &v
	}
	return b, nil
}

// CreateBackupRecord inserts a backup record (reason defaults "manual").
func (s *Store) CreateBackupRecord(ctx context.Context, b BackupRecord) (int64, error) {
	if b.Reason == "" {
		b.Reason = "manual"
	}
	res, err := s.exec(ctx, `INSERT INTO backups (filename, created_at, created_by, reason)
		VALUES (?, ?, ?, ?)`,
		b.Filename, timeArg(b.CreatedAt), idPtrArg(b.CreatedBy), b.Reason)
	if err != nil {
		return 0, wrap("create backup record", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("create backup record: %w", err)
	}
	return id, nil
}

// VacuumInto copies the entire database to targetPath with SQLite
// VACUUM INTO (parent directory must exist; the target must not exist —
// SQLite refuses to overwrite). It runs on the root store: VACUUM cannot
// run inside a transaction. Proven against modernc.org/sqlite in tests
// (PR-08 spike): Exec succeeds, the copy opens clean and passes
// PRAGMA integrity_check.
func (s *Store) VacuumInto(ctx context.Context, targetPath string) error {
	escaped := strings.ReplaceAll(targetPath, "'", "''")
	if _, err := s.exec(ctx, "VACUUM INTO '"+escaped+"'"); err != nil {
		return wrap("vacuum into", err)
	}
	return nil
}

// GetBackupRecord returns one backups row; sql.ErrNoRows when absent.
func (s *Store) GetBackupRecord(ctx context.Context, id int64) (BackupRecord, error) {
	row := s.sqldb.QueryRowContext(ctx, "SELECT "+backupCols+" FROM backups WHERE id = ?", id)
	return scanBackup(row)
}

// ListBackupRecordsPage returns one page of backups (newest first) plus the
// unpaginated total.
func (s *Store) ListBackupRecordsPage(ctx context.Context, limit, offset int) ([]BackupRecord, int, error) {
	var total int
	if err := s.sqldb.QueryRowContext(ctx, "SELECT COUNT(*) FROM backups").Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count backup records: %w", err)
	}
	if limit <= 0 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.sqldb.QueryContext(ctx,
		"SELECT "+backupCols+" FROM backups ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?", limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list backup records page: %w", err)
	}
	defer rows.Close()
	var out []BackupRecord
	for rows.Next() {
		b, err := scanBackup(rows)
		if err != nil {
			return nil, 0, opErr("list backup records page", err)
		}
		out = append(out, b)
	}
	return out, total, rows.Err()
}

// ListBackupRecords returns records newest-first.
func (s *Store) ListBackupRecords(ctx context.Context, limit int) ([]BackupRecord, error) {
	query := "SELECT " + backupCols + " FROM backups ORDER BY created_at DESC, id DESC"
	args := []any{}
	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}
	rows, err := s.sqldb.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list backup records: %w", err)
	}
	defer rows.Close()
	var out []BackupRecord
	for rows.Next() {
		b, err := scanBackup(rows)
		if err != nil {
			return nil, opErr("list backup records", err)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

-- Verbatim sqlite_master DDL of a database created by the Python app
-- (SQLAlchemy create_all, app/models.py), captured 2026-12-13 before
-- app/ was deleted. No schema_version table: the Go runner must stamp
-- a Python-created database instead of re-running the CREATEs.

CREATE TABLE admin_users (
	id INTEGER NOT NULL, 
	username VARCHAR(80) NOT NULL, 
	password_hash VARCHAR(255) NOT NULL, 
	full_name VARCHAR(160) NOT NULL, 
	role VARCHAR(30) NOT NULL, 
	active BOOLEAN NOT NULL, 
	created_at DATETIME NOT NULL, 
	PRIMARY KEY (id)
);
CREATE TABLE attendance (
	id INTEGER NOT NULL, 
	event_id INTEGER NOT NULL, 
	student_id INTEGER NOT NULL, 
	time_in DATETIME NOT NULL, 
	time_out DATETIME, 
	status VARCHAR(20) NOT NULL, 
	method VARCHAR(20) NOT NULL, 
	session_id INTEGER, 
	manual_reason TEXT NOT NULL, 
	created_at DATETIME NOT NULL, 
	updated_at DATETIME NOT NULL, 
	PRIMARY KEY (id), 
	UNIQUE (event_id, student_id), 
	FOREIGN KEY(event_id) REFERENCES events (id) ON DELETE CASCADE, 
	FOREIGN KEY(student_id) REFERENCES students (id), 
	FOREIGN KEY(session_id) REFERENCES attendance_sessions (id)
);
CREATE TABLE attendance_sessions (
	id INTEGER NOT NULL, 
	event_id INTEGER NOT NULL, 
	session_token_hash VARCHAR(64) NOT NULL, 
	csrf_token_hash VARCHAR(64) NOT NULL, 
	student_id INTEGER, 
	ip_address VARCHAR(64) NOT NULL, 
	user_agent_hash VARCHAR(64) NOT NULL, 
	first_seen DATETIME NOT NULL, 
	submitted_at DATETIME, 
	used BOOLEAN NOT NULL, 
	override_allowed BOOLEAN NOT NULL, 
	PRIMARY KEY (id), 
	UNIQUE (event_id, session_token_hash), 
	FOREIGN KEY(event_id) REFERENCES events (id) ON DELETE CASCADE, 
	FOREIGN KEY(student_id) REFERENCES students (id)
);
CREATE TABLE audit_logs (
	id INTEGER NOT NULL, 
	timestamp DATETIME NOT NULL, 
	admin_user_id INTEGER, 
	student_id INTEGER, 
	event_id INTEGER, 
	session_id INTEGER, 
	ip_address VARCHAR(64) NOT NULL, 
	action VARCHAR(80) NOT NULL, 
	result VARCHAR(30) NOT NULL, 
	metadata_json TEXT NOT NULL, 
	PRIMARY KEY (id), 
	FOREIGN KEY(admin_user_id) REFERENCES admin_users (id), 
	FOREIGN KEY(student_id) REFERENCES students (id), 
	FOREIGN KEY(event_id) REFERENCES events (id), 
	FOREIGN KEY(session_id) REFERENCES attendance_sessions (id)
);
CREATE TABLE backups (
	id INTEGER NOT NULL, 
	filename VARCHAR(255) NOT NULL, 
	created_at DATETIME NOT NULL, 
	created_by INTEGER, 
	reason VARCHAR(160) NOT NULL, 
	PRIMARY KEY (id), 
	FOREIGN KEY(created_by) REFERENCES admin_users (id)
);
CREATE TABLE event_codes (
	id INTEGER NOT NULL, 
	event_id INTEGER NOT NULL, 
	code_hash VARCHAR(64) NOT NULL, 
	valid_from DATETIME NOT NULL, 
	valid_until DATETIME NOT NULL, 
	enabled BOOLEAN NOT NULL, 
	PRIMARY KEY (id), 
	FOREIGN KEY(event_id) REFERENCES events (id) ON DELETE CASCADE
);
CREATE TABLE event_participants (
	id INTEGER NOT NULL, 
	event_id INTEGER NOT NULL, 
	student_id INTEGER NOT NULL, 
	PRIMARY KEY (id), 
	UNIQUE (event_id, student_id), 
	FOREIGN KEY(event_id) REFERENCES events (id) ON DELETE CASCADE, 
	FOREIGN KEY(student_id) REFERENCES students (id) ON DELETE CASCADE
);
CREATE TABLE events (
	id INTEGER NOT NULL, 
	name VARCHAR(180) NOT NULL, 
	description TEXT NOT NULL, 
	venue VARCHAR(180) NOT NULL, 
	event_date DATE NOT NULL, 
	attendance_open DATETIME NOT NULL, 
	event_start DATETIME NOT NULL, 
	late_after DATETIME NOT NULL, 
	attendance_close DATETIME NOT NULL, 
	checkout_open DATETIME, 
	checkout_close DATETIME, 
	status VARCHAR(20) NOT NULL, 
	created_by INTEGER, 
	created_at DATETIME NOT NULL, 
	updated_at DATETIME NOT NULL, 
	PRIMARY KEY (id), 
	FOREIGN KEY(created_by) REFERENCES admin_users (id)
);
CREATE TABLE failed_attempts (
	id INTEGER NOT NULL, 
	event_id INTEGER NOT NULL, 
	student_number VARCHAR(40) NOT NULL, 
	session_hash VARCHAR(64) NOT NULL, 
	ip_address VARCHAR(64) NOT NULL, 
	attempted_at DATETIME NOT NULL, 
	PRIMARY KEY (id), 
	FOREIGN KEY(event_id) REFERENCES events (id) ON DELETE CASCADE
);
CREATE TABLE login_sessions (
	id INTEGER NOT NULL, 
	token_hash VARCHAR(64) NOT NULL, 
	csrf_token_hash VARCHAR(64) NOT NULL, 
	admin_user_id INTEGER NOT NULL, 
	expires_at DATETIME NOT NULL, 
	created_at DATETIME NOT NULL, 
	PRIMARY KEY (id), 
	FOREIGN KEY(admin_user_id) REFERENCES admin_users (id) ON DELETE CASCADE
);
CREATE TABLE students (
	id INTEGER NOT NULL, 
	student_number VARCHAR(40) NOT NULL, 
	first_name VARCHAR(80) NOT NULL, 
	middle_name VARCHAR(80) NOT NULL, 
	last_name VARCHAR(80) NOT NULL, 
	program VARCHAR(40) NOT NULL, 
	year_level VARCHAR(20) NOT NULL, 
	section VARCHAR(40) NOT NULL, 
	attendance_pin_hash VARCHAR(255) NOT NULL, 
	status VARCHAR(20) NOT NULL, 
	created_at DATETIME NOT NULL, 
	updated_at DATETIME NOT NULL, 
	PRIMARY KEY (id)
);
CREATE UNIQUE INDEX ix_admin_users_username ON admin_users (username);
CREATE INDEX ix_attempt_scope_time ON failed_attempts (event_id, student_number, ip_address, attempted_at);
CREATE INDEX ix_attendance_event_id ON attendance (event_id);
CREATE INDEX ix_attendance_event_time ON attendance (event_id, time_in);
CREATE INDEX ix_attendance_sessions_event_id ON attendance_sessions (event_id);
CREATE INDEX ix_attendance_sessions_session_token_hash ON attendance_sessions (session_token_hash);
CREATE INDEX ix_attendance_sessions_used ON attendance_sessions (used);
CREATE INDEX ix_attendance_status ON attendance (status);
CREATE INDEX ix_attendance_student_id ON attendance (student_id);
CREATE INDEX ix_audit_logs_action ON audit_logs (action);
CREATE INDEX ix_audit_logs_result ON audit_logs (result);
CREATE INDEX ix_audit_logs_timestamp ON audit_logs (timestamp);
CREATE INDEX ix_event_codes_event_id ON event_codes (event_id);
CREATE INDEX ix_event_participants_event_id ON event_participants (event_id);
CREATE INDEX ix_event_participants_student_id ON event_participants (student_id);
CREATE INDEX ix_events_name ON events (name);
CREATE INDEX ix_events_status ON events (status);
CREATE INDEX ix_failed_attempts_attempted_at ON failed_attempts (attempted_at);
CREATE INDEX ix_failed_attempts_event_id ON failed_attempts (event_id);
CREATE INDEX ix_failed_attempts_ip_address ON failed_attempts (ip_address);
CREATE INDEX ix_failed_attempts_session_hash ON failed_attempts (session_hash);
CREATE INDEX ix_failed_attempts_student_number ON failed_attempts (student_number);
CREATE INDEX ix_login_sessions_admin_user_id ON login_sessions (admin_user_id);
CREATE INDEX ix_login_sessions_expires_at ON login_sessions (expires_at);
CREATE UNIQUE INDEX ix_login_sessions_token_hash ON login_sessions (token_hash);
CREATE INDEX ix_students_last_name ON students (last_name);
CREATE INDEX ix_students_program ON students (program);
CREATE INDEX ix_students_section ON students (section);
CREATE INDEX ix_students_status ON students (status);
CREATE UNIQUE INDEX ix_students_student_number ON students (student_number);
CREATE INDEX ix_students_year_level ON students (year_level);

# Deployment

The application is one statically linked Go binary (Windows or Linux, amd64) plus its data
directory. There is no installer, no service manager requirement, and no runtime dependency:
copy the binary, run it, and keep the data directory on reliable local storage. A service or
scheduled task is an optional convenience, not a requirement.

## Layout

```text
C:\attendance\                      /opt/attendance/
  attendancething.exe               attendancething          # the binary
  data\attendance.db                data/attendance.db       # SQLite database
  backups\YYYY-MM-DD\HHMMSS.db      backups/YYYY-MM-DD/HHMMSS.db
  backups\pre-restore\              backups/pre-restore/
```

The binary creates `data/` and the database on first start and applies embedded migrations.
Backups are written to a `backups/` directory that is a sibling of the database's directory.

## Configuration

Settings come from the **process environment**, never from a file: the binary does not
read a `.env` file (the previous Python version did). `.env.example` is a reference list of
the variable names - copy the values into the environment the server starts in, for example
`$env:ATTENDANCE_TIMEZONE = "Asia/Manila"` before starting it from PowerShell,
`Environment=ATTENDANCE_TIMEZONE=Asia/Manila` in a systemd unit, or the Task Scheduler
action's environment. `serve --host/--port/--db` flags override the environment. The full
variable table and defaults are in [README.md](../README.md#configuration).

## Windows laptop

Copy `attendancething.exe` to `C:\attendance\` and start it from PowerShell:

```powershell
cd C:\attendance
.\attendancething.exe serve --host 0.0.0.0 --port 8000 --db C:\attendance\data\attendance.db
```

`--host 0.0.0.0` is the default and is required for phones to reach the server; pass
`--host` only to override it. Stop the server with Ctrl+C (clean exit 0). Verify from the
server:

```powershell
Invoke-RestMethod http://127.0.0.1:8000/health
```

A `200` response contains `"status":"ok","db":"ok","schema_version":2`. A `503` means the
database or migrations are not ready - read the binary's stderr log.

**Firewall.** Allow inbound TCP 8000 only from the student subnet, plus the admin subnet
if admin laptops are on a separate VLAN. A PowerShell administrator can create the narrowly
scoped rule (`10.20.4.0/24` stands for the admin VLAN - replace it with your actual admin
subnet, or omit it when admins work on the server):

```powershell
New-NetFirewallRule -DisplayName "Local Attendance" -Direction Inbound -Protocol TCP -LocalPort 8000 -RemoteAddress 10.20.0.0/22,10.20.4.0/24 -Action Allow
```

**Open the admin page at the LAN address, not `localhost`.** The QR code and the address
printed on the poster are built from the address in your browser's request, so generate and
print the poster from `http://10.20.0.10:8000/admin` (or `http://attendance.local:8000`).
A poster printed from `http://localhost:8000` encodes `localhost` and sends every phone to
itself.

**Run at sign-in (optional, Task Scheduler).** Create a task with:

- Program: `C:\attendance\attendancething.exe`
- Arguments: `serve --host 0.0.0.0 --port 8000 --db C:\attendance\data\attendance.db`
- Start in: `C:\attendance`
- Trigger: at sign-in; "Stop the task if it runs longer than" disabled.

Or register it from an elevated PowerShell:

```powershell
$action = New-ScheduledTaskAction -Execute "C:\attendance\attendancething.exe" `
  -Argument "serve --host 0.0.0.0 --port 8000 --db C:\attendance\data\attendance.db" `
  -WorkingDirectory "C:\attendance"
Register-ScheduledTask -TaskName "Local Attendance" `
  -Action $action -Trigger (New-ScheduledTaskTrigger -AtLogOn) -User $env:USERNAME
```

**Scheduled backups (optional).** Add a second task pointing at the backup subcommand:

- Program: `C:\attendance\attendancething.exe`
- Arguments: `backup --db C:\attendance\data\attendance.db`
- Start in: `C:\attendance`
- Trigger: every 15 minutes during the event.

The command prints the created path and records a `scheduled` backups row. It uses SQLite's
online backup API, so it is safe while the server is running.

Set the laptop to never sleep while plugged in and keep the clock synchronized before
disconnecting WAN.

## Linux laptop

```bash
sudo useradd --system --home-dir /opt/attendance --shell /usr/sbin/nologin attendance
sudo install -d -o attendance -g attendance -m 0750 /opt/attendance
sudo install -o attendance -g attendance -m 0755 attendancething /opt/attendance/attendancething
sudo -u attendance /opt/attendance/attendancething serve --host 0.0.0.0 --port 8000 --db /opt/attendance/data/attendance.db
```

With UFW (the specific allow rules must precede the general deny; add the admin subnet when
admin laptops are separate):

```text
sudo ufw allow from 10.20.0.0/22 to any port 8000 proto tcp
sudo ufw allow from 10.20.4.0/24 to any port 8000 proto tcp
sudo ufw deny 8000/tcp
```

Verify with `sudo ufw status numbered`.

**systemd unit (optional).** Put this in `/etc/systemd/system/attendance.service`:

```ini
[Unit]
Description=Local Attendance server
After=network-online.target
Wants=network-online.target

[Service]
User=attendance
Group=attendance
WorkingDirectory=/opt/attendance
ExecStart=/opt/attendance/attendancething serve --host 0.0.0.0 --port 8000 --db /opt/attendance/data/attendance.db
Restart=on-failure
RestartSec=3
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
ReadWritePaths=/opt/attendance
UMask=0077

[Install]
WantedBy=multi-user.target
```

Then:

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now attendance
systemctl status attendance
curl -fsS http://127.0.0.1:8000/health
```

For backups, prefer a systemd timer or cron invoking
`/opt/attendance/attendancething backup --db /opt/attendance/data/attendance.db` every 15
minutes during the event. Keep one server process: SQLite serializes writes, and the binary
has no multi-worker mode.

## Upgrade steps

1. Create a backup (`attendancething backup`) and copy it off the machine.
2. Stop the server (Ctrl+C, `Stop-ScheduledTask`, or `systemctl stop attendance`).
3. Replace only the binary; leave `data/` and `backups/` in place.
4. Start the server again. Migrations run before the listener opens; a failed migration is a
   startup error with exit code 1, not a half-serving process.
5. Confirm `GET /health` returns `200` with the expected `schema_version`, then run
   `attendancething smoke --base-url http://127.0.0.1:8000` if the demo dataset is present.

## Optional extras

- A local reverse proxy (port 80, HTTPS, access logs) is optional. Keep all certificates and
  assets local. Set `ATTENDANCE_SECURE_COOKIES=true` only when the browser actually uses
  HTTPS; on plain HTTP it would make the cookies undeliverable.
- A UPS for the router, access points, and server is optional but recommended.
- No cloud database, container runtime, or package manager is needed. SQLite is embedded.

## Production checklist

- Replace the demo admin password and demo PINs; use a venue-only event code.
- Keep `data/` and `backups/` on reliable local storage with free-space monitoring.
- Restrict permissions on `data/`, `backups/`, and any exported PIN list.
- Test restore by copying a backup into a separate test directory and starting the server
  against that copy first (see [MIGRATION_PYTHON_TO_GO.md](MIGRATION_PYTHON_TO_GO.md) for the
  copy-first pattern).
- Block WAN access at the router; the app never needs internet.
- Review [NETWORK.md](NETWORK.md) and [CAPTIVE_PORTAL.md](CAPTIVE_PORTAL.md) before the event.

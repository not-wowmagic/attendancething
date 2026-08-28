# Event operations runbook

## Before the event

- Import the final student roster and protect the PIN distribution file.
- Create the event, verify Asia/Manila times, assign participants, and create the venue-only event code.
- Change the seeded admin password and create individual staff accounts with the least required role.
- Connect the router, gigabit switch, wired APs, server, and UPS. Disconnect/block WAN.
- Confirm the server is `10.20.0.10`, DNS resolves `attendance.local`, client isolation works, and students cannot reach each other or the admin network.
- Test Android, iPhone, Windows, macOS, student success, wrong PIN, duplicate student, device reuse, late status, manual attendance, CSV/PDF export, and backup restore on a spare copy.
- Run `python -m scripts.load_check --requests 1000 --workers 50` against the LAN server and review failures and latency.
- Create a pre-event backup and charge the server and admin laptops.

## During the event

- Keep one operator watching attendance totals, recent failures, AP client count, DHCP pool use, and server health.
- Display the current event code only inside the controlled venue. Change it if it is leaked; end the previous code interval.
- Use manual attendance only after staff verifies the student. Always record a specific reason.
- For a legitimate shared-device/accessibility case, staff should use manual attendance. Do not weaken or time-expire the device lock.
- Create scheduled SQLite backups during long check-in windows. Do not copy the live database file directly; use the backup command/API.
- If the network fails, preserve the server and database, repair DHCP/AP connectivity, and use paper fallback until service returns.

## After the event

- Set the event status to closed or confirm the attendance-close time has passed.
- Export the full report, absent list (blank attendance rows), CSV, and PDF.
- Review manual changes and security-related audit entries.
- Create a final backup, close the application, and copy the final backup plus exports to an encrypted USB drive. Eject it safely and store it according to school policy.
- Retain session/IP/audit data only for the configured operational period, then delete it under an approved policy while preserving required attendance records.
- Export router/AP diagnostics before shutting down the isolated network.


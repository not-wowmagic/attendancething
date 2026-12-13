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
- Print the check-in poster (see "QR poster and check-out" below) and tape it where students queue.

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

## QR poster and check-out

### Print the check-in poster (QR code)

1. Sign in as an event admin and open **Events → the event**. The
   **Check-in QR & poster** panel shows the event's QR code.
2. Open **Printable poster**, check the sheet, and print it (A4
   portrait; the print stylesheet hides the admin navigation). Or print
   the QR PNG directly from the event page.
3. Tape the poster where students queue. Students scan it with their
   phone camera; it opens the check-in page already pinned to this
   event (`/?e=<event id>`).

The QR code encodes only the public check-in URL — no event code, no
PIN, no secret. The poster never prints the event code: students enter
the code staff hand out at the venue, and their own attendance PIN.

If a student has no camera, the poster also prints the plain URL; type
it into the browser instead.

### Check-out procedure

Students check themselves out from the same device they checked in on:

1. After a successful check-in, the confirmation page shows a
   **Check out** button while check-out is open.
2. The student taps it and sees **Checked out at …**. The device stays
   locked for that event afterwards — a second student needs their own
   device (or a staff override on the Device overrides page).

When check-out runs is set on the event's create/edit form:

- **Both checkout times blank (default):** students can check out any
  time during the attendance window.
- **Checkout window set:** check-out is open only between the two
  times (which may run past the attendance close). Before it opens the
  confirmation page says when; after it closes, check-out is refused
  and staff record attendance manually if needed.

Tapping **Check out** twice is harmless: the second tap just shows the
already-recorded check-out time.

### PIN and event-code issuance

- Each student has a six-digit attendance PIN. To reissue one, open
  **Students**, regenerate the student's PIN, and hand over the new PIN
  in person — it is shown once. (Deactivated students cannot check in
  until reactivated.)
- The event code is chosen when the event is created and can be rotated
  from the event page (**Rotate code**) if it leaks; tell students the
  current code verbally or on a venue notice — staff do not print it on
  the poster.
- Reports (**Export CSV/PDF** on the event page) show Time In and
  Time Out per student after check-outs happen.

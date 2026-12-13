# Event runbook

Operational procedures for running an event on the local attendance
server. This file starts with the QR poster and checkout procedures
(PR-09); the full runbook lands in PR-15.

## Print the check-in poster (QR code)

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

## Check-out procedure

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

## PIN and event-code issuance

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

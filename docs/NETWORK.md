# Network design for approximately 1,000 attendees

## Recommended topology

Use one router/firewall, one gigabit switch, three to five wired access points, one server
laptop at `10.20.0.10`, one or two admin laptops on a separate trusted network, and a UPS for
the router, switch, access points, and server. Every access point should use Ethernet
backhaul; wireless repeaters reduce usable airtime and add another failure point during
check-in bursts.

Recommended address plan:

```text
Student subnet       10.20.0.0/22
Router               10.20.0.1
Server               10.20.0.10 (static reservation or static address)
Admin subnet         10.20.4.0/24 (separate VLAN/SSID when supported)
DHCP pool            10.20.0.11 - 10.20.3.254
DNS name             attendance.local -> 10.20.0.10
Student SSID          EVENT-ATTENDANCE
```

A `/24` provides only 254 total addresses and cannot serve 1,000 phones. A `/22` provides
1,022 total addresses; reduce infrastructure addresses or move to a `/21` if staff devices,
retries, or overlapping leases may exceed that ceiling. Use a short event-appropriate DHCP
lease, such as four to eight hours, only after testing the router under load.

## Server binding and reachability

- Run `attendancething serve` with the default `0.0.0.0:8000` bind, or pass
  `--host 0.0.0.0 --port 8000` explicitly. Binding `127.0.0.1` would accept only the server
  itself and phones could not connect.
- Phones open `http://10.20.0.10:8000/` (or `http://attendance.local:8000/`). `localhost` on
  a phone means the phone, never the server. Staff must also open the admin page at that LAN
  address when generating or printing the QR poster: the code encodes the host you used, so
  a poster printed from `localhost` sends every phone to itself.
- The app answers `GET /health` with
  `{"status":"ok","db":"ok","schema_version":2,...}` and `200` when ready, `503` when the
  database is unavailable or migrations are pending. Use it for LAN checks:

  ```powershell
  Invoke-WebRequest http://10.20.0.10:8000/health | Select-Object StatusCode, Content
  ```

  ```bash
  curl -fsS http://10.20.0.10:8000/health
  ```

- The app serves only HTTP. If port 80 or HTTPS is required, put a local reverse proxy in
  front of `127.0.0.1:8000`; enable `ATTENDANCE_SECURE_COOKIES=true` only when the browser
  uses HTTPS.
- Every page, stylesheet, script, QR image, and generated PDF comes from the server itself.
  There is no CDN, external font, analytics, or DNS lookup at request time, so a phone with
  working DNS to nothing still loads the app as long as it can reach the server IP.

## Firewall policy

Apply rules at the router/AP layer, not in the attendance application:

```text
Students -> 10.20.0.10 TCP 8000 (or TCP 80/443 through a local proxy)  ALLOW
Students -> local DNS and DHCP                                         ALLOW
Students -> Internet/WAN                                               BLOCK
Students -> other student clients                                      BLOCK
Students -> admin network                                              BLOCK
Admin network -> attendance server admin port                          ALLOW
```

Enable wireless client isolation on every student SSID. Keep admin devices on a separate
VLAN/SSID when the equipment supports it. Disable WAN physically or by firewall policy. Do
not expose the SQLite file over the network; only the attendance server accesses it.

## Offline operation and DNS

- The event needs no WAN. Expect phones to show "no internet" or "connected, no internet";
  that is the intended state. The captive-portal redirects exist so the browser opens the
  check-in page instead of giving up (see [CAPTIVE_PORTAL.md](CAPTIVE_PORTAL.md)).
- Local DNS should resolve `attendance.local` to `10.20.0.10`. If DNS is unavailable or the
  phone uses a private DNS resolver that bypasses the router, the printed IP URL
  `http://10.20.0.10:8000/` still works - put both on the poster.
- Do not rely on mDNS/`.local` across VLANs or client-isolated SSIDs unless tested; an
  explicit DNS host override is more predictable.
- Capability probes (`/generate_204`, `/gen_204`, `/hotspot-detect.html`, `/ncsi.txt`,
  `/connecttest.txt`) redirect to `/`. The exact verified behavior is recorded in
  [CAPTIVE_PORTAL.md](CAPTIVE_PORTAL.md).

## Capacity and radio planning

- Use dual-band access points capable of the expected client count, mounted with clear line
  of sight.
- Prefer 5 GHz and non-overlapping channels; keep 2.4 GHz available for older phones with
  20 MHz channels.
- Start with 200-300 clients per AP only after a venue survey. Add APs for physical coverage
  and airtime, not merely address capacity.
- Do not run every AP at maximum power; balanced coverage helps clients roam.
- Test DHCP lease issuance, DNS response, captive detection, and 1,000 concurrent
  associations before the event.
- Monitor AP client count, retries, channel utilization, server CPU/disk, and application
  error rate. `attendancething loadcheck --requests 1000 --workers 50` against `/health`
  gives a quick LAN latency baseline.

# Captive portal setup

The application is router-independent. Configure the network gateway to direct captive-portal
probes and ordinary HTTP access to the local server. Never require internet access or an
external captive-portal account.

## Probe behavior (verified)

The binary answers these exact GET paths with `302 Found` and `Location: /`, so Android,
Apple, and Windows probe requests land on the check-in page:

| Probe path | Status | Location |
| --- | --- | --- |
| `/generate_204` (Android) | `302 Found` | `/` |
| `/gen_204` (Android) | `302 Found` | `/` |
| `/hotspot-detect.html` (Apple) | `302 Found` | `/` |
| `/ncsi.txt` (Windows) | `302 Found` | `/` |
| `/connecttest.txt` (Windows) | `302 Found` | `/` |

Verified against the built binary (`attendancething 0.2.0-test`) on 2026-12-13 with
`curl.exe -sS -D - -o NUL http://127.0.0.1:18015/<path>`:

```text
/generate_204 -> HTTP/1.1 302 Found | Location: /
/gen_204 -> HTTP/1.1 302 Found | Location: /
/hotspot-detect.html -> HTTP/1.1 302 Found | Location: /
/ncsi.txt -> HTTP/1.1 302 Found | Location: /
/connecttest.txt -> HTTP/1.1 302 Found | Location: /
```

Probes are matched exactly; a probe path an OS adds in a future release returns the normal
`404` page and will not open the portal automatically. Test the actual phones at the venue.
The redirect points at `/` (the check-in page), not at a login wall - the device session and
event code are enforced by the check-in form itself.

## Common setup pattern

1. Reserve `10.20.0.10` for the server and run `attendancething serve` on
   `0.0.0.0:8000` (the default).
2. Configure local DNS so `attendance.local` resolves to `10.20.0.10`.
3. Permit DHCP, DNS, and HTTP/HTTPS to the server before portal authorization.
4. Redirect unauthenticated HTTP requests to `http://10.20.0.10:8000/` or a local reverse
   proxy on port 80.
5. Do not intercept HTTPS. Modern clients reject forged certificates.
6. Keep users in the restricted network after submission; the application does not grant
   internet access.

## Router options

- **OpenWrt:** use openNDS or NoDogSplash with the local portal as the splash target. Add the
  server to the preauthenticated allow list and block WAN forwarding.
- **OPNsense/pfSense:** create a captive portal zone for the student VLAN, allow the server as
  a permitted destination, and set a local DNS host override.
- **MikroTik:** use HotSpot on the student bridge/VLAN, point login/redirect handling at the
  server, and add a walled-garden rule for the local server only.
- **Generic router:** if no captive feature exists, use local DNS plus an HTTP
  redirect/welcome page. Print `http://attendance.local:8000` and
  `http://10.20.0.10:8000` as fallback addresses.

Exact menu names vary by release. Export the known-good router configuration before the
event.

## Device testing

- **Android:** forget the SSID, reconnect, confirm "Sign in to network," submit, reconnect,
  and verify the same session remains locked when cookies persist.
- **iPhone/iPad:** forget the SSID, reconnect, confirm Captive Network Assistant opens, and
  verify the form works without relying on a new tab.
- **Windows:** reconnect and test the network sign-in prompt plus a manual visit to
  `http://attendance.local:8000`.
- **macOS:** reconnect and test Captive Network Assistant and Safari fallback.

Test at least one older Android device, private/randomized Wi-Fi addressing, DHCP renewal,
airplane-mode reconnect, and a device with captive-assistant disabled. Captive behavior is
not identical across systems. If the portal does not open, instruct the student to open a
browser and visit `http://attendance.local:8000` (or the printed IP address).

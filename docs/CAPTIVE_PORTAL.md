# Captive portal setup

The application is router-independent. Configure the network gateway to direct captive-portal probes and ordinary HTTP access to the local server. Never require internet access or an external captive-portal account.

## Common setup pattern

1. Reserve `10.20.0.10` for the server and bind Uvicorn to `0.0.0.0`.
2. Configure local DNS so `attendance.local` resolves to `10.20.0.10`.
3. Permit DHCP, DNS, and HTTP/HTTPS to the server before portal authorization.
4. Redirect unauthenticated HTTP requests to `http://10.20.0.10:8000/` or a local reverse proxy on port 80.
5. Do not intercept HTTPS. Modern clients reject forged certificates.
6. Keep users in the restricted network after submission; the application does not grant internet access.

The app answers common Android, Apple, and Windows captive-detection paths with a redirect to `/`. Probe behavior changes between OS versions, so the venue test is mandatory.

## Router options

- **OpenWrt:** use openNDS or NoDogSplash with the local portal as the splash target. Add the server to the preauthenticated allow list and block WAN forwarding.
- **OPNsense/pfSense:** create a captive portal zone for the student VLAN, allow the server as a permitted destination, and set a local DNS host override.
- **MikroTik:** use HotSpot on the student bridge/VLAN, point login/redirect handling at the server, and add a walled-garden rule for the local server only.
- **Generic router:** if no captive feature exists, use local DNS plus an HTTP redirect/welcome page. Print `http://attendance.local` and `http://10.20.0.10:8000` as fallback addresses.

Exact menu names vary by release. Export the known-good router configuration before the event.

## Device testing

- **Android:** forget the SSID, reconnect, confirm “Sign in to network,” submit, reconnect, and verify the same session remains locked when cookies persist.
- **iPhone/iPad:** forget the SSID, reconnect, confirm Captive Network Assistant opens, and verify the form works without relying on a new tab.
- **Windows:** reconnect and test the network sign-in prompt plus a manual visit to `http://attendance.local`.
- **macOS:** reconnect and test Captive Network Assistant and Safari fallback.

Test at least one older Android device, private/randomized Wi-Fi addressing, DHCP renewal, airplane-mode reconnect, and a device with captive-assistant disabled. Captive behavior is not identical across systems. If the portal does not open, instruct the student to open a browser and visit `http://attendance.local`.


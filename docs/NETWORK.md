# Network design for approximately 1,000 attendees

## Recommended topology

Use one router/firewall, one gigabit switch, three to five wired access points, one server laptop at `10.20.0.10`, one or two admin laptops on a separate trusted network, and a UPS for the router, switch, access points, and server. Every access point should use Ethernet backhaul; wireless repeaters reduce usable airtime and add another failure point during check-in bursts.

Recommended address plan:

```text
Student subnet       10.20.0.0/22
Router               10.20.0.1
Server               10.20.0.10 (static reservation or static address)
DHCP pool            10.20.1.1 - 10.20.3.254
DNS name             attendance.local -> 10.20.0.10
Student SSID          EVENT-ATTENDANCE
```

A `/24` provides only 254 total addresses and cannot serve 1,000 phones. A `/22` provides 1,022 total addresses; reduce infrastructure addresses or move to a `/21` if staff devices, retries, or overlapping leases may exceed that ceiling. Use a short event-appropriate DHCP lease, such as four to eight hours, only after testing the router under load.

## Firewall policy

Apply rules at the router/AP layer, not in the attendance application:

```text
Students -> 10.20.0.10 TCP 8000 (or TCP 80/443 through a local proxy)  ALLOW
Students -> local DNS and DHCP                                         ALLOW
Students -> Internet/WAN                                               BLOCK
Students -> other student clients                                     BLOCK
Students -> admin network                                              BLOCK
Admin network -> attendance server admin port                          ALLOW
```

Enable wireless client isolation on every student SSID. Keep admin devices on a separate VLAN/SSID when the equipment supports it. Disable WAN physically or by firewall policy. Do not expose SQLite over the network; only FastAPI accesses it.

## Capacity and radio planning

- Use dual-band access points capable of the expected client count, mounted with clear line of sight.
- Prefer 5 GHz and non-overlapping channels; keep 2.4 GHz available for older phones with 20 MHz channels.
- Start with 200-300 clients per AP only after a venue survey. Add APs for physical coverage and airtime, not merely address capacity.
- Do not run every AP at maximum power; balanced coverage helps clients roam.
- Test DHCP lease issuance, DNS response, captive detection, and 1,000 concurrent associations before the event.
- Monitor AP client count, retries, channel utilization, server CPU/disk, and application error rate.


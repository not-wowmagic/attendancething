# Local deployment

## Windows laptop

Install Python 3.11+, create the virtual environment from the README, seed or import data, then run:

```powershell
.venv\Scripts\uvicorn.exe app.main:app --host 0.0.0.0 --port 8000 --workers 1
```

Use one worker with SQLite so writes remain coordinated. Allow inbound TCP 8000 only from `10.20.0.0/22` in Windows Defender Firewall. A PowerShell administrator can create a narrowly scoped rule:

```powershell
New-NetFirewallRule -DisplayName "Local Attendance" -Direction Inbound -Protocol TCP -LocalPort 8000 -RemoteAddress 10.20.0.0/22 -Action Allow
```

Use Task Scheduler to run the server at sign-in and `python -m scripts.backup` every 15 minutes during the event. Set the laptop to never sleep while plugged in.

## Linux laptop

Run Uvicorn under a dedicated unprivileged account and a systemd service, bound to `0.0.0.0:8000`. With UFW:

```text
sudo ufw allow from 10.20.0.0/22 to any port 8000 proto tcp
sudo ufw deny 8000/tcp
```

Put the specific allow rule before the general deny and verify with `ufw status numbered`. Use a systemd timer or cron for `python -m scripts.backup`.

## Production checklist

- Set a unique `.env` secret, protect filesystem permissions, and remove demo credentials.
- Keep `data/` and `backups/` on reliable local storage with free-space monitoring.
- Use a local reverse proxy only if port 80, HTTPS, or access logs are needed; store all certificates/assets locally.
- Do not use multiple Uvicorn workers with SQLite. Move to PostgreSQL before horizontal server scaling.
- Test restore by copying a backup into a separate test directory and starting the application against it.
- Keep server time synchronized before WAN disconnection; compare it with a trusted clock during the event.


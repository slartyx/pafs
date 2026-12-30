# Security Policy

## Reporting a Vulnerability

Please **do not** open a public GitHub issue for security vulnerabilities.

Instead, report vulnerabilities privately via GitHub's **Private Vulnerability Reporting** (Security → Advisories → Report a vulnerability) on this repository. Include steps to reproduce and the affected version (`GET /healthz`).

## Supported Versions

Only the latest release on `main` receives security fixes.

## Security Notes for Operators

- **Reverse proxy & HTTPS:** When exposing plain.audio.fs outside your LAN, put it behind an HTTPS reverse proxy and set `PAFS_TRUSTED_PROXIES` so `Secure` cookies, per-client login throttling and the check who may use the cast devices of the server's network use the real client IP. The server log names a proxy that is missing there. If the proxy runs on the same host, bind `127.0.0.1:${PAFS_PORT:-8080}:8080` in `docker-compose.yml`.
- **Compromised account:** Set a new password. That ends all sessions, the Subsonic app password and the signed cast links of the user.
- **Failed logins:** They are logged with the client IP and lock out after a few attempts, see [the manual](docs/manual.md#failed-logins) (also for fail2ban).
- **Admin trust model:** Admin accounts can configure library root paths in the web UI. In Docker, the container runs as non-root (`uid 65532`, `read_only: true`, `cap_drop: ALL`) with music mounted read-only under `/music`. On native Windows/Linux installs, only grant admin rights to trusted users, as the process can read any path accessible to its OS user.
- **Auth mode:** Keep `PAFS_AUTH_MODE=users` (default). `PAFS_AUTH_MODE=none` is intended strictly for isolated LANs; a host name of your own has to be in `PAFS_ALLOWED_HOSTS` then.
- **Download permission:** It limits the download functions only. Everybody who can log in can play, and playing sends the original file.
- **Subsonic debugging:** `PAFS_SUBSONIC_LOG` is for temporary troubleshooting only; disable it afterwards and remove any generated log files, as they may capture client request details.

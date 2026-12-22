# Alerts

Offbook reports trouble it finds in the background: a failed [job](scheduled-jobs.md), including backups and low disk space, and a bank connection that stops syncing. Alerts always go to the log as `[job][ALERT]`. Set either address to receive them elsewhere:

| Setting | Default | Meaning |
|---|---|---|
| `NOTIFY_NTFY_URL` | unset | An [ntfy](https://ntfy.sh) topic |
| `NOTIFY_WEBHOOK_URL` | unset | Receives `{"subject","detail","time"}` as JSON |
| `NOTIFY_THROTTLE_MINUTES` | `360` | The same alert is sent at most once in this window |
| `LOW_DISK_THRESHOLD_PCT` | `10` | Alert when less than this share is free |
| `DISK_CHECK_PATH` | `/` | The file system to measure |

Offbook cannot report that it is down itself. Point an uptime checker that can reach it at `/api/v1/health`, which returns 200 when the backend and database work.

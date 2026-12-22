# ADR 0041: One instance for one family

## Status

Accepted. Supersedes [ADR 0016](0016-tailscale-per-instance-deployment.md) and, for backups only, the systemd timers in [ADR 0020](0020-in-app-job-runner.md).

## Context

The repository carried tooling for running several instances side by side, each with its own Tailscale container, update timer, backup timer and notification script. It also carried a delivery process for unattended agents: a goal certificate, a comparison matrix against a commercial product and a stability soak. One family uses one instance on a NAS, and it runs the two published images from its own Compose file. None of that tooling was connected to it, so the backups it promised never ran there either.

## Decision

- Offbook is designed for one family on one instance. How that instance is reached (LAN, VPN, reverse proxy) is up to its owner.
- `make deploy` starts that one shape from a checkout. The NAS uses the images.
- The backend backs up its own database into `BACKUP_DIR`, nightly and before every upgrade. Anything that runs the image gets backups by setting one variable and mounting one directory.
- CI checks what can break the app: contracts, tests, migrations, schema, every acceptance journey and a restore drill. Whether the product is good enough is the owner's call, not a certificate.

## Consequences

A backup needs the backend to be running. That is acceptable: while it is down, the book does not change. Dumps share the host's disks, so an off-site copy is the job of the host's own backup.

# Deploying Syltech

One server on AWS (us-east-1, account rebuilt 2026-12-12 after the first one expired), the "Syltech" instance: t3.small (2 vCPU, 2 GB, about $15 a month), Ubuntu 26.04,
30 GB disk, Elastic IP **54.235.246.94**, reachable at **https://54-235-246-94.sslip.io** until a real domain is set.

| Piece | Where | What it does |
|---|---|---|
| Terraform | `infra/terraform` | Elastic IP and firewall openings (WireGuard 51820/udp, OpenVPN 1194/tcp for RouterOS 6, HTTP/3 443/udp) around the existing instance |
| Ansible setup | `infra/ansible/setup.yml` | Docker, 1 GB swap, automatic security updates, key-only SSH, fail2ban, and removes the parts of Ubuntu a Docker-only server doesn't use (safe to re-run) |
| Ansible deploy | `infra/ansible/deploy.yml` | Copies compose/Caddy files, creates `.env` once with fresh secrets, pulls images, migrates, restarts, checks HTTPS |
| GitHub Actions | `.github/workflows/ci.yml` | On push to `main`: tests → build and push images to ghcr.io → run the Ansible deploy |
| Stack | `docker-compose.prod.yml` | Three containers: Postgres (`infra/postgres`, Alpine's PostgreSQL 17), syld (the whole server in one Go binary, dashboard included) and Caddy (automatic HTTPS) |

## Everyday

Push to `main`. GitHub Actions tests, builds and deploys; the deploy job fails (and the old version keeps running)
if the new one doesn't come up healthy.

## By hand

```sh
cd infra/terraform && terraform apply                     # network pieces
cd infra/ansible
ANSIBLE_PRIVATE_KEY_FILE=~/.ssh/ansible ansible-playbook setup.yml
ANSIBLE_PRIVATE_KEY_FILE=~/.ssh/ansible ansible-playbook deploy.yml \
  -e image_tag=<sha> -e ghcr_user=<github user> -e ghcr_token=<token with read:packages>
ssh -i ~/.ssh/ansible ubuntu@54.235.246.94                 # then: cd /opt/syltech && docker compose -f docker-compose.prod.yml ps
```

## What the server runs

Worked out on a 2 GB test server and applied to the main server when it was resized (2026-12-21).
Syltech itself uses about 85 MB of memory and 0.3 GB of disk; the rest is Ubuntu.

**Needed**

| Piece | Why |
|---|---|
| Docker (`docker.io`, `containerd`, `runc`, `docker-compose-v2`) | Runs the three containers (about 110 MB of memory for the engine itself) |
| `ssh` | How we and the deploy sign in |
| `systemd` (journald, networkd, resolved, logind, udevd) | Ubuntu's core: logs, network, DNS |
| `chrony` | Keeps the clock right: HTTPS certificates, M-Pesa timestamps and sign-in tokens depend on it |
| `cron` | Runs the database backup every 6 hours |
| `unattended-upgrades` | Installs security updates automatically |
| `fail2ban` | Blocks addresses guessing SSH logins |
| `acpid` | Lets AWS stop or restart the server cleanly |
| `cloud-init` | Sets the server up on its first boot (idle afterwards; no running process) |
| `rsyslog`, `irqbalance`, `polkit`, `dbus` | Small (3–9 MB each) and parts of Ubuntu lean on them |
| The 1 GB swap file | Lets a sudden memory spike slow things down instead of crashing them; almost none of it is in use (the server uses about 600 MB of 2 GB) |

**Not needed (removed by `setup.yml`)**

| Piece | What it's for | Frees |
|---|---|---|
| `fwupd` | Firmware updates for physical machines; a cloud server has none | 40 MB memory, 19 MB disk |
| `networkd-dispatcher` | Runs scripts when the network changes; we have none | 22 MB memory |
| `snapd` with `amazon-ssm-agent` | AWS Systems Manager sign-in, which only works with an IAM role (we have none; SSH is our way in). Kept automatically if a role is ever attached | 32 MB memory, about 0.3 GB disk |
| `udisks2`, `packagekit` | Desktop-style disk mounting and a graphical package manager's back end | 12 MB memory |
| `ModemManager` | Mobile-broadband modems | 9 MB memory |
| `multipath-tools` | Storage networks with several paths to a disk | 9 MB memory |
| `open-vm-tools`, `lxd-agent-loader` | Helpers for VMware and LXD, not AWS | |
| `apport` | Sends crash reports to Canonical (syld records its own) | |
| `sysstat` | System statistics; syld's Health page does this | |
| `plymouth` | The boot splash screen | |
| `landscape-common`, `motd-news`, update notices | Login banners and Canonical's paid management service | |
| `python3-botocore` and friends | AWS's Python library; nothing on the server uses it | 0.15 GB disk |
| Kernel headers (`linux-headers-*`) | Only for building kernel modules; WireGuard is already in the kernel | 0.13 GB disk |
| `appstream`, `command-not-found` | The software-centre catalogue and "did you mean" hints, downloaded with every update | 0.1 GB disk |
| apt's downloaded packages and translations | Kept after installing; never needed again (`/etc/apt/apt.conf.d/99syltech-lean`) | 0.2 GB disk |
| Half the swap file (2 GB → 1 GB) | | 1 GB disk |

Together, on the test server: memory in use 656 → about 600 MB, disk in use 5.0 → 3.0 GB of 18 GB. The main server after
its resize and clean-up: about 520 MB of 1.9 GB memory in use, 3.0 GB of 28 GB disk. What's left:
Ubuntu's programs 1.35 GB (the kernel and drivers, Docker 0.33 GB, Python and Perl, which security updates and
first-boot setup need), swap 1 GB, apt's working index 0.2 GB, Syltech 0.3 GB. Also removed: `git` and the full Perl it brings (about 0.1 GB): servers never use git, since CI checks the code out on
GitHub's machines and the server only pulls finished images. Kept although not strictly needed: `vim` and `curl` (handy when
something goes wrong), and `linux-perf` (the kernel package expects it).

## Secrets

`/opt/syltech/.env` on the server is created on the first deploy and never overwritten. It holds the database
password, Django/JWT keys, the WireGuard key and the **field encryption key**. Copy it somewhere safe (a password
manager): without it, stored payment and SMS keys can't be decrypted. The first platform admin's password is in
`/home/ubuntu/syltech-admin.txt`, and the hidden root account's (`superuser@syltech.co.ke`: a superuser nobody can delete,
switch off or demote, never listed in the console) in `/home/ubuntu/syltech-superuser.txt`. Change both after signing
in, then delete the files.

GitHub secret `DEPLOY_SSH_KEY` is a key that can only log in as `ubuntu` on this server (`~/.ssh/syltech_deploy`).

## Backups

- **On the server:** `infra/backup/server-backup.sh` dumps the database every 6 hours (cron, set up by the deploy)
  into `/opt/syltech/backups`, and keeps 7 days.
- **On the owner's computer:** `infra/backup/install-pull.sh <server ip>` installs a systemd user timer. It runs
  hourly while the computer is on, and catches up after it was off.
  - It copies new dumps, and the server's `.env` (a dated copy whenever it changes), into `~/Backups/syltech`.
  - `.env` holds the encryption key, so keep that folder private.
- **Restore on a fresh server**, after the first deploy:
  1. Put the saved `.env` back in `/opt/syltech` before the first deploy, so the keys match.
  2. Then run:
     ```sh
     docker compose -f docker-compose.prod.yml exec -T postgres pg_restore -U syltech -d syltech --clean --if-exists < syltech-<stamp>.dump
     ```
- **Still to do:** a copy off this computer (S3 or another region).

## Instance changes done once with the AWS CLI

Disk 8 → 30 GB (`modify-volume`), type t3.micro → c7i-flex.large (stop, `modify-instance-attribute`, start), and
the admin/deploy SSH keys added through user data (the console key pair isn't on this machine and the IAM user
can't use EC2 Instance Connect).

Resized c7i-flex.large (4 GB) → t3.small (2 GB) on 2026-12-21, once the Go rewrite cut memory use to about 0.5 GB:
laptop backup, EBS snapshot `snap-01b424fb263604769` ("syltech-before-resize"), containers stopped, instance stopped,
type changed, CPU credits set to `standard` (no surprise charges if the CPU runs hot), started, `setup.yml` re-run.
The Elastic IP and all data stayed. The snapshot can be deleted once the server has run well for a few weeks.

CloudWatch alarms (Terraform, `main.tf`): `syltech-recover` moves the server to healthy hardware when AWS's own
checks fail; `syltech-reboot` restarts it when the server itself stops answering. The 2 GB test server used for the
rewrite is removed (`test_server` defaults to `false` in `test-server.tf`; set it to `true` to bring one back).

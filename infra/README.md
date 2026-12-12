# Deploying Syltech

One server on AWS (us-east-1, account rebuilt 2026-12-12 after the first one expired), the "Syltech" instance: c7i-flex.large (2 vCPU, 4 GB), Ubuntu 26.04,
30 GB disk, Elastic IP **54.235.246.94**, reachable at **https://54-235-246-94.sslip.io** until a real domain is set.

| Piece | Where | What it does |
|---|---|---|
| Terraform | `infra/terraform` | Elastic IP and firewall openings (WireGuard 51820/udp, OpenVPN 1194/tcp for RouterOS 6, HTTP/3 443/udp) around the existing instance |
| Ansible setup | `infra/ansible/setup.yml` | Docker, 2 GB swap, automatic security updates, key-only SSH, fail2ban (safe to re-run) |
| Ansible deploy | `infra/ansible/deploy.yml` | Copies compose/Caddy files, creates `.env` once with fresh secrets, pulls images, migrates, restarts, checks HTTPS |
| GitHub Actions | `.github/workflows/ci.yml` | On push to `main`: tests → build and push images to ghcr.io → run the Ansible deploy |
| Stack | `docker-compose.prod.yml` | Postgres, PgBouncer, Redis, API, workers, router gateway (WireGuard), Next.js, Caddy (automatic HTTPS) |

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
- **Still to do:** a copy off this computer (S3 or another region), and a CloudWatch alarm on the instance status
  check.

## Instance changes done once with the AWS CLI

Disk 8 → 30 GB (`modify-volume`), type t3.micro → c7i-flex.large (stop, `modify-instance-attribute`, start), and
the admin/deploy SSH keys added through user data (the console key pair isn't on this machine and the IAM user
can't use EC2 Instance Connect).

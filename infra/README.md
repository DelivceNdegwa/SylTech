# Deploying Syltech

One server on AWS (us-east-1), the "Syltech" instance: c7i-flex.large (2 vCPU, 4 GB), Ubuntu 26.04,
30 GB disk, Elastic IP **50.16.18.94**, reachable at **https://50-16-18-94.sslip.io** until a real domain is set.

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
ssh -i ~/.ssh/ansible ubuntu@50.16.18.94                 # then: cd /opt/syltech && docker compose -f docker-compose.prod.yml ps
```

## Secrets

`/opt/syltech/.env` on the server is created on the first deploy and never overwritten. It holds the database
password, Django/JWT keys, the WireGuard key and the **field encryption key**. Copy it somewhere safe (a password
manager): without it, stored payment and SMS keys can't be decrypted. The first platform admin's password is in
`/home/ubuntu/syltech-admin.txt` (change it after signing in, then delete the file).

GitHub secret `DEPLOY_SSH_KEY` is a key that can only log in as `ubuntu` on this server (`~/.ssh/syltech_deploy`).

## Backups (to do before real customers)

Nightly `pg_dump` of the database to S3 (or another region), kept 14 days, plus a copy of `.env`; test a restore
once. Add a CloudWatch alarm on the instance status check.

## Instance changes done once with the AWS CLI

Disk 8 → 30 GB (`modify-volume`), type t3.micro → c7i-flex.large (stop, `modify-instance-attribute`, start), and
the admin/deploy SSH keys added through user data (the console key pair isn't on this machine and the IAM user
can't use EC2 Instance Connect).

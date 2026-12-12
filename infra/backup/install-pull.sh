#!/bin/sh
# Install the hourly pull on this computer (systemd user timer; runs while the computer is on, and catches up
# after it was off). Usage: infra/backup/install-pull.sh <server ip> [ssh key, default ~/.ssh/ansible]
set -eu
HOST=${1:?server ip}
KEY=${2:-$HOME/.ssh/ansible}
HERE=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$HOME/.config/systemd/user" "$HOME/.local/bin"
install -m 755 "$HERE/pull-backups.sh" "$HOME/.local/bin/syltech-pull-backups"
printf 'HOST=%s\nKEY=%s\n' "$HOST" "$KEY" > "$HOME/.config/syltech-backup.conf"
cat > "$HOME/.config/systemd/user/syltech-backup.service" <<UNIT
[Unit]
Description=Pull Syltech database backups from the server
After=network-online.target

[Service]
Type=oneshot
ExecStart=$HOME/.local/bin/syltech-pull-backups
UNIT
cat > "$HOME/.config/systemd/user/syltech-backup.timer" <<UNIT
[Unit]
Description=Pull Syltech backups hourly while this computer is on

[Timer]
OnBootSec=5min
OnUnitActiveSec=1h
Persistent=true

[Install]
WantedBy=timers.target
UNIT
systemctl --user daemon-reload
systemctl --user enable --now syltech-backup.timer
echo "Installed. Backups go to ~/Backups/syltech. Run now: systemctl --user start syltech-backup.service"

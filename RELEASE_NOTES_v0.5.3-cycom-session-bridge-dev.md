# v0.5.3-cycom-session-bridge-dev — Session bridge starts on KDE Plasma

## Fixed

- On systemd-booted KDE Plasma the desktop session bridge XDG autostart entry
  ran under `user@UID.service`, failed the login-session cgroup check and left a
  failed unit after every login. The system installer now starts the bridge from
  `/etc/xdg/plasma-workspace/env/`, which Plasma sources inside the login
  session, and the XDG entry is skipped on KDE (`NotShowIn=KDE;`).

A `flock` in the script keeps a single instance even if you already start the
bridge from your own `~/.config/plasma-workspace/env` script.

## Upgrade

Re-run `sudo scripts/install-systemd.sh`, then log out and back in.

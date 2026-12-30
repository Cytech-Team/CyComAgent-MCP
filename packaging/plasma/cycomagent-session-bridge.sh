#!/bin/sh
# Plasma sources this inside the login session (session-*.scope), which the
# bridge requires. XDG autostart cannot do that on systemd-booted Plasma: it
# runs entries in user@.service/app.slice.
if [ "$XDG_SESSION_CLASS" != greeter ] && [ -x /usr/local/bin/cycomagent ] && [ -n "$XDG_RUNTIME_DIR" ]; then
  (
    sleep 2
    export XDG_CURRENT_DESKTOP=KDE
    export XDG_SESSION_DESKTOP=KDE
    exec /usr/bin/flock -n "$XDG_RUNTIME_DIR/cycomagent-session-bridge.lock" /usr/local/bin/cycomagent --session-bridge
  ) </dev/null >>"$XDG_RUNTIME_DIR/cycomagent-session-bridge.log" 2>&1 &
fi

#!/bin/sh
set -eu

config_path="$(/usr/local/bin/pinchtab config path)"

if [ -z "${PINCHTAB_CONFIG:-}" ] && [ ! -f "$config_path" ]; then
  /usr/local/bin/pinchtab config init >/dev/null
  /usr/local/bin/pinchtab config set server.bind "0.0.0.0" >/dev/null
  if [ -n "${PINCHTAB_TOKEN:-}" ]; then
    /usr/local/bin/pinchtab config set server.token "$PINCHTAB_TOKEN" >/dev/null
  fi
fi

exec "$@"

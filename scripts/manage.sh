#!/usr/bin/env bash
# Runs the home-server stack with rootless podman compose and a systemd user unit.
# Every path is relative to this checkout, so the clone can live anywhere.
set -Eeuo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
readonly ROOT
readonly IMAGE="localhost/my-ticket:latest"
readonly ENV_FILE="${ROOT}/.env"
readonly DATA="${ROOT}/data"
readonly UNIT="my-ticket.service"

die() { echo "$*" >&2; exit 1; }

compose() { podman compose --env-file "${ENV_FILE}" -f "${ROOT}/compose.yaml" "$@"; }

need_env() { [[ -f "${ENV_FILE}" ]] || die "missing .env: run '$0 password' first"; }

build() { podman build --build-arg "VERSION=$("${ROOT}/scripts/version.sh")" -t "${IMAGE}" -f "${ROOT}/Dockerfile" "${ROOT}"; }

services() {
  # Tailscale starts once it has a key or a saved login; until then the app runs on loopback only.
  if grep -Eq "^TS_AUTHKEY=['\"]?[^'\"[:space:]]" "${ENV_FILE}" || [[ -s "${DATA}/tailscale/tailscaled.state" ]]; then
    echo tailscale app caddy
  else
    echo app caddy
  fi
}

up() {
  need_env
  mkdir -p -m 700 "${DATA}/app" "${DATA}/tailscale"
  # shellcheck disable=SC2046 # word splitting of the service list is intended
  compose up -d $(services)
}

# read_secret reads one line from stdin without echoing it on a terminal.
read_secret() {
  local secret
  if [[ -t 0 ]]; then
    printf 'Password: ' >&2
    stty -echo
    trap 'stty echo' EXIT
  fi
  IFS= read -r secret || true
  if [[ -t 0 ]]; then
    stty echo
    trap - EXIT
    echo >&2
  fi
  [[ ${#secret} -ge 8 ]] || die "password must have at least 8 characters"
  printf '%s' "${secret}"
}

# password without a login reads the first account's password for a new install, stores only
# its bcrypt hash in .env and creates .env with a random session key on first use. The server
# moves the hash into its database on the first start. With a login it changes that account's
# password in the running server's database and ends its sessions (an admin who forgot theirs).
password() {
  local login="${1:-}" secret hash
  if [[ -n "${login}" ]]; then
    need_env
    secret="$(read_secret)"
    printf '%s\n' "${secret}" | compose exec -T app /usr/local/bin/my-ticket password "${login}"
    unset secret
    return
  fi
  podman image exists "${IMAGE}" || build
  secret="$(read_secret)"
  hash="$(printf '%s\n' "${secret}" | podman run --rm -i --network none --entrypoint /usr/local/bin/mt "${IMAGE}" password-hash)"
  unset secret
  [[ "${hash}" == \$2* ]] || die "could not hash the password"
  (
    umask 077
    local tmp="${ENV_FILE}.tmp"
    if [[ -f "${ENV_FILE}" ]]; then
      grep -v '^MT_PASSWORD_HASH=' "${ENV_FILE}" >"${tmp}" || true
    else
      # Single quotes keep compose from expanding the '$' signs in secrets.
      printf "MT_SESSION_KEY='%s'\nMT_VAPID_PUBLIC=\nMT_VAPID_PRIVATE=\nTS_HOSTNAME=my-ticket\nTS_AUTHKEY=\nTS_EXTRA_ARGS=\nMT_LOCAL_PORT=18035\n" \
        "$(head -c 32 /dev/urandom | base64 | tr -d '\n')" >"${tmp}"
    fi
    printf "MT_PASSWORD_HASH='%s'\n" "${hash}" >>"${tmp}"
    chmod 600 "${tmp}"
    mv "${tmp}" "${ENV_FILE}"
  )
  echo "updated ${ENV_FILE}; restart the app to apply" >&2
}

backup() {
  need_env
  compose exec -T app /usr/local/bin/my-ticket backup
}

# restore replaces the live database with a snapshot and keeps the old files beside it.
restore() {
  need_env
  local src="${1:-}" stamp old
  [[ -f "${src}" ]] || die "usage: $0 restore <backup.db>"
  stamp="$(date -u +%Y%m%dT%H%M%SZ)"
  old="${DATA}/app/before-restore-${stamp}"
  compose stop app
  mkdir -p -m 700 "${old}"
  for f in my-ticket.db my-ticket.db-wal my-ticket.db-shm; do
    if [[ -e "${DATA}/app/${f}" ]]; then mv "${DATA}/app/${f}" "${old}/"; fi
  done
  install -m 600 "${src}" "${DATA}/app/my-ticket.db"
  compose start app
  echo "restored ${src}; previous files are in ${old}" >&2
}

install_unit() {
  local dir="${XDG_CONFIG_HOME:-${HOME}/.config}/systemd/user"
  mkdir -p "${dir}"
  cat >"${dir}/${UNIT}" <<EOF
[Unit]
Description=my-ticket container stack
Wants=network-online.target
After=network-online.target

[Service]
Type=oneshot
RemainAfterExit=yes
WorkingDirectory=${ROOT}
ExecStart=${ROOT}/scripts/manage.sh up
ExecStop=${ROOT}/scripts/manage.sh down
TimeoutStartSec=300
TimeoutStopSec=120

[Install]
WantedBy=default.target
EOF
  systemctl --user daemon-reload
  systemctl --user enable "${UNIT}"
}

case "${1:-}" in
  build) build ;;
  password) shift; password "${1:-}" ;;
  install) install_unit ;;
  up) up ;;
  down) need_env; compose down ;;
  deploy)
    git -C "${ROOT}" pull --ff-only
    build
    need_env
    compose down
    up
    compose ps
    ;;
  ps | status) need_env; compose ps ;;
  logs) need_env; shift; compose logs -f --tail 200 "$@" ;;
  backup) backup ;;
  restore) shift; restore "${1:-}" ;;
  *) die "usage: $0 {build|password [login]|install|up|down|deploy|ps|logs [service...]|backup|restore <file>}" ;;
esac

#!/usr/bin/env bash
# The version every build of this checkout carries (SPEC §19).
#   version.sh        print it: VERSION, plus +<commit> unless HEAD is the commit tagged v<VERSION>
#   version.sh check  fail unless the Mac app's Cargo.toml, Cargo.lock and Info.plist say VERSION
# Without git (a tarball, a Docker build context) only VERSION is printed.
set -Eeuo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
readonly ROOT

die() { echo "$*" >&2; exit 1; }

version="$(tr -d '[:space:]' < "${ROOT}/VERSION")"
[[ "${version}" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "VERSION must look like 0.1.0, got '${version}'"

# A checkout nested in some other repository is not a git checkout of its own.
in_git() {
  local top
  top="$(git -C "${ROOT}" rev-parse --show-toplevel 2>/dev/null)" || return 1
  [[ "$(cd "${top}" && pwd -P)" == "${ROOT}" ]]
}

display() {
  if in_git && git -C "${ROOT}" rev-parse -q --verify HEAD >/dev/null 2>&1; then
    local head tagged
    head="$(git -C "${ROOT}" rev-parse HEAD)"
    tagged="$(git -C "${ROOT}" rev-parse -q --verify "refs/tags/v${version}^{commit}" 2>/dev/null || true)"
    if [[ "${head}" != "${tagged}" ]]; then
      echo "${version}+$(git -C "${ROOT}" rev-parse --short=7 HEAD)"
      return
    fi
  fi
  echo "${version}"
}

check() {
  local file found status=0
  file="${ROOT}/mac/Cargo.toml"
  if [[ -f "${file}" ]]; then
    found="$(sed -n 's/^version = "\(.*\)"$/\1/p' "${file}" | head -n 1)"
    [[ "${found}" == "${version}" ]] || { echo "mac/Cargo.toml version is '${found}', VERSION is '${version}'" >&2; status=1; }
  fi
  file="${ROOT}/mac/Cargo.lock"
  if [[ -f "${file}" ]]; then
    found="$(awk '/^name = "my-ticket-mac"$/ { getline; gsub(/version = |"/, ""); print; exit }' "${file}")"
    [[ "${found}" == "${version}" ]] || { echo "mac/Cargo.lock lists my-ticket-mac '${found}', VERSION is '${version}'" >&2; status=1; }
  fi
  file="${ROOT}/mac/Info.plist"
  if [[ -f "${file}" ]]; then
    found="$(awk '/<key>CFBundleShortVersionString<\/key>/ { getline; gsub(/<\/?string>|[[:space:]]/, ""); print; exit }' "${file}")"
    [[ "${found}" == "${version}" ]] || { echo "mac/Info.plist CFBundleShortVersionString is '${found}', VERSION is '${version}'" >&2; status=1; }
  fi
  return "${status}"
}

case "${1:-}" in
  "") display ;;
  check) check ;;
  *) die "usage: $0 [check]" ;;
esac

#!/usr/bin/env bash
# Tags the release in VERSION (SPEC §19).
#   release.sh        check everything, then tag v<VERSION> on HEAD. Nothing leaves this machine.
#   PUBLISH=1 release.sh   also push the tag and create the GitHub release from CHANGELOG.md.
#   release.sh notes [VERSION]   print that version's section of CHANGELOG.md (default: VERSION).
# RELEASE_CHECK is the command that must pass first (default: make check); RELEASE_REMOTE the remote to push to.
set -Eeuo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
readonly ROOT
readonly CHANGELOG="${ROOT}/CHANGELOG.md"

die() { echo "release: $*" >&2; exit 1; }

version() {
  local v
  v="$(tr -d '[:space:]' < "${ROOT}/VERSION")"
  [[ "${v}" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "VERSION must look like 0.1.0, got '${v}'"
  echo "${v}"
}

# The lines under "## <version>" up to the next "## " heading.
section() {
  awk -v v="$1" '
    /^## / { if (on) exit; split($0, w, /[ \t]+/); on = (w[2] == v); next }
    on { print }
  ' "${CHANGELOG}"
}

# The first "## x.y.z" heading; "## 다음 버전" above it is where unreleased changes pile up.
top_version() {
  awk '/^## [0-9]+\.[0-9]+\.[0-9]+([ \t]|$)/ { split($0, w, /[ \t]+/); print w[2]; exit }' "${CHANGELOG}"
}

if [[ "${1:-}" == "notes" ]]; then
  section "${2:-$(version)}"
  exit 0
fi
[[ $# -eq 0 ]] || die "usage: $0 [notes [VERSION]]"

v="$(version)"
tag="v${v}"
remote="${RELEASE_REMOTE:-origin}"

[[ -f "${CHANGELOG}" ]] || die "CHANGELOG.md is missing"
top="$(top_version)"
[[ -n "${top}" ]] || die "CHANGELOG.md has no '## x.y.z' section"
[[ "${top}" == "${v}" ]] || die "VERSION is ${v} but the top version in CHANGELOG.md is ${top}"
# A section of only headings and blank lines is empty.
[[ -n "$(section "${v}" | grep -v -E '^[[:space:]]*(#.*)?$' || true)" ]] || die "the ${v} section of CHANGELOG.md is empty"

"${ROOT}/scripts/version.sh" check || die "the Mac app's version differs from VERSION"

[[ -z "$(git -C "${ROOT}" status --porcelain)" ]] || die "the working tree is not clean"
if git -C "${ROOT}" rev-parse -q --verify "refs/tags/${tag}" >/dev/null; then
  die "tag ${tag} already exists"
fi
if [[ "${PUBLISH:-}" == "1" ]] && git -C "${ROOT}" ls-remote --exit-code --tags "${remote}" "refs/tags/${tag}" >/dev/null 2>&1; then
  die "tag ${tag} already exists on ${remote}"
fi

echo "release: running ${RELEASE_CHECK:-make check}"
(cd "${ROOT}" && bash -c "${RELEASE_CHECK:-make check}") || die "the check failed"

# A check can touch files (generated code); a release must be exactly what is committed.
[[ -z "$(git -C "${ROOT}" status --porcelain)" ]] || die "the check changed the working tree"

git -C "${ROOT}" tag "${tag}"
echo "release: tagged ${tag} at $(git -C "${ROOT}" rev-parse --short HEAD)"

if [[ "${PUBLISH:-}" != "1" ]]; then
  echo "release: not published. Run 'make release PUBLISH=1' to push ${tag} and create the GitHub release."
  exit 0
fi

notes="$(mktemp)"
trap 'rm -f "${notes}"' EXIT
section "${v}" > "${notes}"
git -C "${ROOT}" push "${remote}" "refs/tags/${tag}"
(cd "${ROOT}" && gh release create "${tag}" --title "${tag}" --notes-file "${notes}")
echo "release: published ${tag}"

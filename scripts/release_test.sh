#!/usr/bin/env bash
# Tests scripts/version.sh and scripts/release.sh in throwaway repositories. Nothing here touches this
# checkout's tags or any remote: the "remote" is a bare repository in a temp folder and gh is a stub.
set -Eeuo pipefail

SRC="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
TMP="$(cd "$(mktemp -d)" && pwd -P)"
trap 'rm -rf "${TMP}"' EXIT

# `make release` runs this through `make check` with these set for the real release; the tests set their own.
unset RELEASE_CHECK PUBLISH RELEASE_REMOTE

# The user's git config (signing, hooks, templates) must not leak into the test repositories.
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
export GIT_AUTHOR_NAME=test GIT_AUTHOR_EMAIL=test@example.invalid GIT_COMMITTER_NAME=test GIT_COMMITTER_EMAIL=test@example.invalid

failures=0
fail() { echo "FAIL: $*" >&2; failures=$((failures + 1)); }
pass() { echo "ok: $*"; }

# new_repo NAME VERSION: a repository with the files the scripts read, committed.
new_repo() {
  local dir="${TMP}/$1"
  mkdir -p "${dir}/scripts" "${dir}/mac"
  cp "${SRC}/version.sh" "${SRC}/release.sh" "${dir}/scripts/"
  printf '%s\n' "$2" > "${dir}/VERSION"
  cat > "${dir}/CHANGELOG.md" <<CHANGES
# 변경 내용

## 다음 버전

### 추가

## $2 (2026-01-01)

### 추가

- 첫 기능
- 둘째 기능

## 0.0.1 (2025-01-01)

- 옛 기능
CHANGES
  printf '[package]\nname = "my-ticket-mac"\nversion = "%s"\nedition = "2021"\n' "$2" > "${dir}/mac/Cargo.toml"
  printf '[[package]]\nname = "my-ticket-mac"\nversion = "%s"\n' "$2" > "${dir}/mac/Cargo.lock"
  printf '<dict>\n\t<key>CFBundleShortVersionString</key>\n\t<string>%s</string>\n</dict>\n' "$2" > "${dir}/mac/Info.plist"
  git -C "${dir}" init -q -b main
  git -C "${dir}" add -A
  git -C "${dir}" commit -q -m "initial"
  echo "${dir}"
}

# run DIR CMD...: runs a script of that repo, keeping its output in ${TMP}/out.
run() {
  local dir="$1"; shift
  (cd "${dir}" && env RELEASE_CHECK="${RELEASE_CHECK:-true}" "$@") > "${TMP}/out" 2>&1
}

expect_version() { # NAME DIR WANT
  local got
  got="$(run "$2" scripts/version.sh && cat "${TMP}/out")" || true
  [[ "${got}" == "$3" ]] && pass "$1" || fail "$1: got '${got}', want '$3'"
}

expect_refused() { # NAME DIR WORDS ENV...
  local name="$1" dir="$2" words="$3"; shift 3
  if run "${dir}" "$@" scripts/release.sh; then
    fail "${name}: release went through"
  elif ! grep -q -- "${words}" "${TMP}/out"; then
    fail "${name}: refused, but not for '${words}': $(cat "${TMP}/out")"
  elif git -C "${dir}" rev-parse -q --verify refs/tags/v1.2.3 >/dev/null; then
    fail "${name}: refused but a tag was made"
  else
    pass "${name}"
  fi
}

# --- version.sh ---------------------------------------------------------------
repo="$(new_repo ver 1.2.3)"
short="$(git -C "${repo}" rev-parse --short=7 HEAD)"
expect_version "an untagged commit carries its commit" "${repo}" "1.2.3+${short}"
git -C "${repo}" tag v1.2.3
expect_version "the tagged commit is the plain version" "${repo}" "1.2.3"
echo change > "${repo}/note.txt"; git -C "${repo}" add note.txt; git -C "${repo}" commit -q -m "after the tag"
short="$(git -C "${repo}" rev-parse --short=7 HEAD)"
expect_version "a commit after the tag carries its commit" "${repo}" "1.2.3+${short}"
git -C "${repo}" tag v9.9.9
expect_version "only the tag of VERSION counts" "${repo}" "1.2.3+${short}"

plain="${TMP}/tarball"; mkdir -p "${plain}/scripts"; cp "${SRC}/version.sh" "${plain}/scripts/"; echo 4.5.6 > "${plain}/VERSION"
expect_version "no git: the version alone" "${plain}" "4.5.6"
mkdir -p "${repo}/nested/scripts"; cp "${SRC}/version.sh" "${repo}/nested/scripts/"; echo 4.5.6 > "${repo}/nested/VERSION"
expect_version "a folder inside another repository is not a checkout" "${repo}/nested" "4.5.6"
echo "1.2" > "${plain}/VERSION"
if run "${plain}" scripts/version.sh; then fail "a malformed VERSION was accepted"; else pass "a malformed VERSION is refused"; fi

echo "1.2.3" > "${repo}/VERSION"
sed -i.bak 's/^version = "1.2.3"/version = "1.2.4"/' "${repo}/mac/Cargo.toml"; rm -f "${repo}/mac/Cargo.toml.bak"
if run "${repo}" scripts/version.sh check; then fail "check missed a Cargo.toml mismatch"; elif grep -q "Cargo.toml" "${TMP}/out"; then pass "check names the Cargo.toml mismatch"; else fail "check output: $(cat "${TMP}/out")"; fi
git -C "${repo}" checkout -q mac/Cargo.toml
sed -i.bak 's/<string>1.2.3</<string>1.2.4</' "${repo}/mac/Info.plist"; rm -f "${repo}/mac/Info.plist.bak"
if run "${repo}" scripts/version.sh check; then fail "check missed an Info.plist mismatch"; elif grep -q "Info.plist" "${TMP}/out"; then pass "check names the Info.plist mismatch"; else fail "check output: $(cat "${TMP}/out")"; fi
git -C "${repo}" checkout -q mac/Info.plist
sed -i.bak 's/^version = "1.2.3"/version = "1.2.4"/' "${repo}/mac/Cargo.lock"; rm -f "${repo}/mac/Cargo.lock.bak"
if run "${repo}" scripts/version.sh check; then fail "check missed a Cargo.lock mismatch"; elif grep -q "Cargo.lock" "${TMP}/out"; then pass "check names the Cargo.lock mismatch"; else fail "check output: $(cat "${TMP}/out")"; fi

# --- release.sh: what it refuses ----------------------------------------------
repo="$(new_repo differ 1.2.3)"
echo "1.3.0" > "${repo}/VERSION"; git -C "${repo}" commit -q -am "bump VERSION only"
expect_refused "VERSION and CHANGELOG.md differ" "${repo}" "top version in CHANGELOG.md is 1.2.3"

repo="$(new_repo empty 1.2.3)"
printf '# 변경 내용\n\n## 다음 버전\n\n- 아직 안 나간 것\n\n## 1.2.3 (2026-01-01)\n\n### 추가\n\n### 수정\n\n## 0.0.1\n\n- 옛 기능\n' > "${repo}/CHANGELOG.md"
git -C "${repo}" commit -q -am "empty section"
expect_refused "an empty version section" "${repo}" "section of CHANGELOG.md is empty"

repo="$(new_repo nosection 1.2.3)"
printf '# 변경 내용\n\n## 다음 버전\n\n- 것\n' > "${repo}/CHANGELOG.md"; git -C "${repo}" commit -q -am "no versions"
expect_refused "a CHANGELOG.md without versions" "${repo}" "no '## x.y.z' section"

repo="$(new_repo dirty 1.2.3)"
echo more >> "${repo}/CHANGELOG.md"
expect_refused "a dirty tree" "${repo}" "not clean"
echo stray > "${repo}/stray.txt"; git -C "${repo}" checkout -q CHANGELOG.md
expect_refused "an untracked file" "${repo}" "not clean"

repo="$(new_repo taken 1.2.3)"
git -C "${repo}" tag v1.2.3
if run "${repo}" scripts/release.sh && :; then fail "an existing tag was accepted"; elif grep -q "already exists" "${TMP}/out"; then pass "an existing tag"; else fail "existing tag: $(cat "${TMP}/out")"; fi

repo="$(new_repo failing 1.2.3)"
RELEASE_CHECK=false expect_refused "a failing check" "${repo}" "the check failed"

repo="$(new_repo touching 1.2.3)"
RELEASE_CHECK='echo changed >> VERSION.generated' expect_refused "a check that dirties the tree" "${repo}" "changed the working tree"

repo="$(new_repo macdiffers 1.2.3)"
sed -i.bak 's/<string>1.2.3</<string>1.2.4</' "${repo}/mac/Info.plist"; rm -f "${repo}/mac/Info.plist.bak"; git -C "${repo}" commit -q -am "plist"
expect_refused "a Mac app version that differs" "${repo}" "Mac app's version differs"

# --- release.sh: what it does -------------------------------------------------
repo="$(new_repo good 1.2.3)"
if run "${repo}" scripts/release.sh; then
  [[ "$(git -C "${repo}" rev-parse refs/tags/v1.2.3^{commit})" == "$(git -C "${repo}" rev-parse HEAD)" ]] && pass "tags HEAD with v<VERSION>" || fail "the tag is not on HEAD"
  [[ "$(run "${repo}" scripts/version.sh && cat "${TMP}/out")" == "1.2.3" ]] && pass "the tagged commit builds as the plain version" || fail "tagged build version"
else
  fail "a good release was refused: $(cat "${TMP}/out")"
fi

[[ "$(run "${repo}" scripts/release.sh notes && cat "${TMP}/out")" == *"둘째 기능"* ]] && pass "notes prints the section" || fail "notes output"
[[ "$(run "${repo}" scripts/release.sh notes && cat "${TMP}/out")" != *"옛 기능"* ]] && pass "notes stops at the next version" || fail "notes ran on"

# PUBLISH: a bare repository as the remote and a gh that only writes down what it was asked.
stub="${TMP}/stub"; mkdir -p "${stub}"
cat > "${stub}/gh" <<'GH'
#!/usr/bin/env bash
printf '%s\n' "$@" > "${GH_LOG}.args"
while [[ $# -gt 0 ]]; do
  if [[ "$1" == "--notes-file" ]]; then cp "$2" "${GH_LOG}.notes"; fi
  shift
done
GH
chmod +x "${stub}/gh"
export GH_LOG="${TMP}/gh"

repo="$(new_repo local 1.2.3)"
git init -q --bare -b main "${TMP}/local-remote.git"
git -C "${repo}" remote add origin "${TMP}/local-remote.git"
git -C "${repo}" push -q origin main
if run "${repo}" env PATH="${stub}:${PATH}" scripts/release.sh; then
  if [[ -z "$(git -C "${TMP}/local-remote.git" tag -l)" && ! -e "${GH_LOG}.args" ]]; then pass "without PUBLISH nothing is pushed and gh is not called"; else fail "released without PUBLISH"; fi
else
  fail "local release failed: $(cat "${TMP}/out")"
fi

repo="$(new_repo published 1.2.3)"
rm -rf "${TMP}/published-remote.git"; git init -q --bare -b main "${TMP}/published-remote.git"
git -C "${repo}" remote add origin "${TMP}/published-remote.git"
git -C "${repo}" push -q origin main
if run "${repo}" env PATH="${stub}:${PATH}" PUBLISH=1 scripts/release.sh; then
  [[ "$(git -C "${TMP}/published-remote.git" tag -l)" == "v1.2.3" ]] && pass "PUBLISH pushes the tag" || fail "tag not on the remote"
  grep -qx "v1.2.3" "${GH_LOG}.args" && grep -qx "release" "${GH_LOG}.args" && grep -qx "create" "${GH_LOG}.args" && pass "PUBLISH calls gh release create v1.2.3" || fail "gh args: $(cat "${GH_LOG}.args")"
  grep -q "둘째 기능" "${GH_LOG}.notes" && ! grep -q "옛 기능" "${GH_LOG}.notes" && pass "the release notes are that version's section" || fail "gh notes: $(cat "${GH_LOG}.notes")"
else
  fail "PUBLISH release failed: $(cat "${TMP}/out")"
fi

repo="$(new_repo remote-tag 1.2.3)"
rm -rf "${TMP}/taken-remote.git"; git init -q --bare -b main "${TMP}/taken-remote.git"
git -C "${repo}" remote add origin "${TMP}/taken-remote.git"
git -C "${repo}" push -q origin main
git -C "${repo}" tag v1.2.3; git -C "${repo}" push -q origin v1.2.3; git -C "${repo}" tag -d v1.2.3 >/dev/null
rm -f "${GH_LOG}.args"
if run "${repo}" env PATH="${stub}:${PATH}" PUBLISH=1 scripts/release.sh; then fail "a tag that exists on the remote was accepted"; elif grep -q "already exists on origin" "${TMP}/out" && ! git -C "${repo}" rev-parse -q --verify refs/tags/v1.2.3 >/dev/null; then pass "a tag that exists on the remote is refused before tagging"; else fail "remote tag: $(cat "${TMP}/out")"; fi

if [[ "${failures}" -gt 0 ]]; then
  echo "${failures} failed" >&2
  exit 1
fi
echo "all release script tests passed"

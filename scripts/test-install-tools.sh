#!/usr/bin/env bash
# test-install-tools.sh — scripts/install-tools.sh against a fake release and a
# fake fetch (no network): a fresh install downloads once into the shared
# cache and links it; a re-run downloads nothing; an entry another root holds
# is copied in without a download, and one whose binary is not the pinned one
# is never used; a tarball whose checksum is not the pinned one installs
# nothing; a shared cache this command cannot write falls back to the
# checkout's .tools/cache; a link to anything but the pinned binary is
# replaced; a version with no pinned sums installs nothing.
#
#   scripts/test-install-tools.sh        (seconds; needs bash, tar, flock, coreutils)
set -euo pipefail
script=$(cd "$(dirname "$0")" && pwd)/install-tools.sh
tmp=$(mktemp -d "${TMPDIR:-/tmp}/test-install-tools.XXXXXX")
trap 'chmod -R u+w "$tmp" 2>/dev/null; rm -rf "$tmp"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }
sha() { if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1; else shasum -a 256 "$1" | cut -d' ' -f1; fi; }

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$(uname -m)" in x86_64|amd64) arch=amd64 ;; aarch64|arm64) arch=arm64 ;; *) arch=$(uname -m) ;; esac
plat=$os-$arch P=$(echo "$plat" | tr '[:lower:]-' '[:upper:]_')
v=9.9.9 key=golangci-lint@v9.9.9-$plat

# The fake release: a tarball holding a golangci-lint that reports v9.9.9, and
# a tampered one whose binary differs.
mkdir -p "$tmp/rel/golangci-lint-$v-$plat" "$tmp/srv" "$tmp/bad/golangci-lint-$v-$plat"
printf '#!/bin/sh\necho "golangci-lint has version %s built with fake"\n' "$v" >"$tmp/rel/golangci-lint-$v-$plat/golangci-lint"
chmod +x "$tmp/rel/golangci-lint-$v-$plat/golangci-lint"
tar -czf "$tmp/srv/golangci-lint-$v-$plat.tar.gz" -C "$tmp/rel" "golangci-lint-$v-$plat"
printf '#!/bin/sh\necho evil\n' >"$tmp/bad/golangci-lint-$v-$plat/golangci-lint"
chmod +x "$tmp/bad/golangci-lint-$v-$plat/golangci-lint"
tar -czf "$tmp/bad.tar.gz" -C "$tmp/bad" "golangci-lint-$v-$plat"
cat >"$tmp/sums.env" <<EOF
GOLANGCI_LINT_SUMS_VERSION=v$v
GOLANGCI_LINT_SHA256_$P=$(sha "$tmp/srv/golangci-lint-$v-$plat.tar.gz")
GOLANGCI_LINT_BIN_SHA256_$P=$(sha "$tmp/rel/golangci-lint-$v-$plat/golangci-lint")
EOF

# The fake fetch: serves $tmp/srv by base name, logs each URL, and fails every
# download under FETCH_FAIL=1 (so a case can prove it needs no network).
cat >"$tmp/fetch" <<EOF
#!/usr/bin/env bash
echo "\$1" >>"$tmp/fetch.log"
[ "\${FETCH_FAIL:-}" = 1 ] && exit 22
cp "$tmp/srv/\${1##*/}" "\$2"
EOF
chmod +x "$tmp/fetch"

# fresh <name>: a new home, cache and checkout; sets the run environment.
fresh() {
  c=$tmp/$1
  mkdir -p "$c/home" "$c/sys"
  : >"$tmp/fetch.log"
  shared=$c/xdg/reliant-tools-v2 tools=$c/co/.tools
}
run() {
  env -u RELIANT_TOOLS_CACHE -u RELIANT_TOOLS_CACHE_PRIVATE -u RELIANT_TOOLS_CACHE_FALLBACK -u RELIANT_CREDSANDBOX_VERSION -u WORKSPACE_CACHE_DIR \
    HOME="$c/home" XDG_CACHE_HOME="$c/xdg" TOOL_CACHE_SYSTEM_ROOTS="$c/sys" TOOLS_DIR="$tools" \
    TOOL_VERSIONS_FILE="$tmp/sums.env" TOOLS_FETCH="$tmp/fetch" GOLANGCI_LINT_VERSION=v$v "$@" "$script" golangci-lint
}
fetches() { grep -c . "$tmp/fetch.log" || true; }
linked() { readlink "$tools/bin/golangci-lint"; }

# 1. A fresh install downloads once into the shared cache and links it.
fresh fresh
run >"$c/out" 2>&1 || { cat "$c/out"; fail "a fresh install failed"; }
[ "$(fetches)" = 1 ] || fail "a fresh install fetched $(fetches) times, want 1"
[ -f "$shared/$key/.complete" ] || fail "no ready entry in the shared cache"
[ "$(linked)" = "$shared/$key/golangci-lint" ] || fail "linked to '$(linked)', want the shared entry"
"$tools/bin/golangci-lint" | grep -q "has version $v" || fail "the linked binary is not the release"
[ -z "$(ls -A "$shared/.staging")" ] || fail "staging left behind: $(ls -A "$shared/.staging")"

# 2. A re-run, and a second checkout on the same cache, download nothing.
: >"$tmp/fetch.log"
run FETCH_FAIL=1 >"$c/out" 2>&1 || { cat "$c/out"; fail "a re-run needed the network"; }
tools=$c/co2/.tools
run FETCH_FAIL=1 >"$c/out" 2>&1 || { cat "$c/out"; fail "a second checkout did not link the cached entry without the network"; }
[ "$(linked)" = "$shared/$key/golangci-lint" ] || fail "the second checkout linked '$(linked)'"
[ "$(fetches)" = 0 ] || fail "cached runs fetched $(fetches) times"

# 3. An entry only another root holds (control-plane's, pr-fix's) is copied
# into the install root, checked, with no download; the link never leads there.
fresh other
mkdir -p "$c/sys/$key"
cp "$tmp/rel/golangci-lint-$v-$plat/golangci-lint" "$c/sys/$key/golangci-lint"
: >"$c/sys/$key/.complete"
run FETCH_FAIL=1 >"$c/out" 2>&1 || { cat "$c/out"; fail "an entry in another root was not reused without the network"; }
[ "$(linked)" = "$shared/$key/golangci-lint" ] || fail "linked to '$(linked)', want a checked copy in the shared cache"
[ "$(fetches)" = 0 ] || fail "reusing another root's entry fetched"

# 4. ... unless its binary is not the pinned one: then it is ignored.
fresh tampered
mkdir -p "$c/sys/$key"
cp "$tmp/bad/golangci-lint-$v-$plat/golangci-lint" "$c/sys/$key/golangci-lint"
: >"$c/sys/$key/.complete"
if run FETCH_FAIL=1 >"$c/out" 2>&1; then fail "a tampered entry in another root was used"; fi
[ ! -e "$tools/bin/golangci-lint" ] || fail "a tampered entry was linked"
run >"$c/out" 2>&1 || { cat "$c/out"; fail "the release was not downloaded past a tampered entry"; }
"$tools/bin/golangci-lint" | grep -q "has version $v" || fail "a tampered entry ran"

# 5. A tarball whose sha256 is not the pinned one installs nothing.
fresh mismatch
cp "$tmp/srv/golangci-lint-$v-$plat.tar.gz" "$tmp/good.tar.gz"
cp "$tmp/bad.tar.gz" "$tmp/srv/golangci-lint-$v-$plat.tar.gz"
if run >"$c/out" 2>&1; then fail "a checksum mismatch installed"; fi
cp "$tmp/good.tar.gz" "$tmp/srv/golangci-lint-$v-$plat.tar.gz"
grep -q 'checksum mismatch' "$c/out" || { cat "$c/out"; fail "the mismatch is not named"; }
[ ! -e "$shared/$key" ] || fail "a mismatched download left an entry"
if [ -e "$tools/bin/golangci-lint" ] || [ -L "$tools/bin/golangci-lint" ]; then fail "a mismatched download was linked"; fi
[ -z "$(ls -A "$shared/.staging")" ] || fail "a mismatched download left staging behind"

# 6. A shared cache this command cannot write (Reliant's credentials:none
# sandbox) falls back to the checkout's own cache.
fresh readonly
mkdir -p "$shared"
chmod 0555 "$shared"
if [ -w "$shared" ]; then
  echo "skip: $shared stays writable after chmod 0555 (running as root), so the unwritable-cache case did not run"
else
  run >"$c/out" 2>&1 || { cat "$c/out"; fail "an unwritable shared cache failed the install"; }
  [ "$(linked)" = "$tools/cache/$key/golangci-lint" ] || fail "linked to '$(linked)', want the checkout's cache"
  [ -f "$tools/cache/$key/.complete" ] || fail "no ready entry in the checkout's cache"
fi
chmod 0755 "$shared"

# 7. A link to anything but the pinned binary is replaced, never run.
fresh relink
mkdir -p "$tools/bin"
ln -s "$tmp/bad/golangci-lint-$v-$plat/golangci-lint" "$tools/bin/golangci-lint"
run >"$c/out" 2>&1 || { cat "$c/out"; fail "a bad link was not replaced"; }
[ "$(linked)" = "$shared/$key/golangci-lint" ] || fail "the bad link still leads to '$(linked)'"

# 8. A pin scripts/tool-versions.env has no sums for installs nothing.
fresh unpinned
if run GOLANGCI_LINT_VERSION=v9.9.10 >"$c/out" 2>&1; then fail "an unpinned version installed"; fi
grep -q -- '--sums v9.9.10' "$c/out" || { cat "$c/out"; fail "the refusal does not name --sums"; }
[ "$(fetches)" = 0 ] || fail "an unpinned version fetched"

# 9. RELIANT_TOOLS_CACHE_PRIVATE is the install root of an uncredentialed command.
fresh private
run RELIANT_TOOLS_CACHE_PRIVATE="$c/private" >"$c/out" 2>&1 || { cat "$c/out"; fail "the private cache failed"; }
[ "$(linked)" = "$c/private/$key/golangci-lint" ] || fail "linked to '$(linked)', want the private cache"

# 10. --pin prints the pin.
[ "$(GOLANGCI_LINT_VERSION=2.1.0 "$script" --pin golangci-lint)" = v2.1.0 ] || fail "--pin does not print v2.1.0"

echo "PASS: test-install-tools.sh"

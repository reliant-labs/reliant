#!/usr/bin/env bash
# test-forge.sh — scripts/forge.sh against fake forge, reliant and go binaries
# on a PATH holding nothing else: FORGE_BIN wins; a forge on PATH or in
# .tools/bin runs only when it is the pin (any forge for a `dev` pin); then
# the pin through reliant (`reliant forge` in the project; outside it, the
# pinned build reliant's hand-off keeps, never reliant's own forge); then
# `go install …@<pin>` once into the user cache, run directly so forge's own
# exit status (2, not `go run`'s 1) reaches the caller; and with none of them
# it fails with 127. --machine takes any forge and never `go install`. The pin
# is the nearest forge.yaml above the working directory, else the script's own
# checkout's.
#
#   scripts/test-forge.sh        (seconds; needs only bash and coreutils)
set -euo pipefail
src=$(cd "$(dirname "$0")" && pwd)/forge.sh
tmp=$(mktemp -d "${TMPDIR:-/tmp}/test-forge.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
# The go-install cache (step 4) goes here, never in the real user cache.
export XDG_CACHE_HOME=$tmp/xdg
fail() { echo "FAIL: $*" >&2; exit 1; }

pin=v1.2.3-0.20260101000000-abcdefabcdef
other=v1.2.2

# The tools forge.sh itself needs, and nothing that could be a forge.
mkdir -p "$tmp/tools"
for t in bash sed head tr dirname env find uname mkdir chmod mktemp mv rm cat wc ln tar gzip awk; do
  ln -s "$(command -v "$t")" "$tmp/tools/$t"
done
# One sha256 tool, whichever this machine has (step 4b verifies with it).
for t in sha256sum shasum; do
  if command -v "$t" >/dev/null 2>&1; then
    ln -s "$(command -v "$t")" "$tmp/tools/$t"
    break
  fi
done

# fake <dir> <name> <version>: a program that reports the version and echoes
# what it ran with (`<name> <args>`), exiting 3 for the args "exit3".
fake() {
  mkdir -p "$1"
  cat >"$1/$2" <<EOF
#!/usr/bin/env bash
if [ "\${1:-}" = --version ] || [ "\${1:-} \${2:-}" = "forge --version" ]; then echo "$2 version $3 (fake)"; exit 0; fi
echo "$1/$2 \$*"
[ "\${1:-}" = exit3 ] && exit 3
exit 0
EOF
  chmod +x "$1/$2"
}

# A project with the pin, a subdirectory, and the script in its scripts/.
proj=$tmp/proj
mkdir -p "$proj/sub/dir" "$proj/scripts"
printf 'name: x\nforge_version: %s # the pin\n' "$pin" >"$proj/forge.yaml"
cp "$src" "$proj/scripts/forge.sh"
script=$proj/scripts/forge.sh

fake "$tmp/at-pin" forge "$pin"
fake "$tmp/at-other" forge "$other"
fake "$tmp/rel" reliant "v9"
# A go that can only `go install` the pin: into $GOBIN, a forge that echoes
# its arguments and exits 2 or 3 for the args "exit2" / "exit3". Each call is
# logged to go.calls; FAKE_GO_FAIL makes the build fail.
mkdir -p "$tmp/go"
cat >"$tmp/go/go" <<EOF
#!/usr/bin/env bash
echo "\$*" >>"$tmp/go.calls"
[[ "\${1:-} \${2:-}" == "install github.com/reliant-labs/forge/cmd/forge@v"* ]] || { echo "fake go: unexpected \$*" >&2; exit 2; }
[ -n "\${GOBIN:-}" ] && [ "\${GOFLAGS:-}" = -trimpath ] || { echo "fake go: GOBIN or GOFLAGS unset" >&2; exit 1; }
[ -z "\${FAKE_GO_FAIL:-}" ] || { echo "fake go: build failed" >&2; exit 1; }
cat >"\$GOBIN/forge" <<'FORGE'
#!/usr/bin/env bash
echo "go-installed \$*"
case "\${1:-}" in exit2) exit 2 ;; exit3) exit 3 ;; esac
exit 0
FORGE
chmod +x "\$GOBIN/forge"
EOF
chmod +x "$tmp/go/go"
plat=$(uname -s | tr '[:upper:]' '[:lower:]')-$(uname -m)
installed=$XDG_CACHE_HOME/reliant-forge/$pin/$plat/forge

# which <dir> <PATH extra> [args...]: forge.sh --which run in dir.
which() {
  local dir=$1 extra=$2; shift 2
  (cd "$dir" && env -u FORGE_BIN PATH="$tmp/tools${extra:+:$extra}" "$script" "$@" --which 2>/dev/null)
}
check() { # want, got, what
  [ "$2" = "$1" ] || fail "$3: got '$2', want '$1'"
}

check "$tmp/at-pin/forge" "$(which "$proj" "$tmp/at-pin:$tmp/rel:$tmp/go")" "forge on PATH at the pin"
check "$tmp/at-pin/forge" "$(which "$proj/sub/dir" "$tmp/at-pin")" "the pin of the nearest forge.yaml above"
check "/given/forge" "$(cd "$proj" && FORGE_BIN=/given/forge PATH="$tmp/tools:$tmp/at-pin" "$script" --which)" "FORGE_BIN"
check "reliant forge" "$(which "$proj" "$tmp/at-other:$tmp/rel:$tmp/go")" "forge on PATH at another version"

mkdir -p "$proj/.tools/bin"
cp "$tmp/at-pin/forge" "$proj/.tools/bin/forge"
check "$proj/.tools/bin/forge" "$(which "$proj" "$tmp/at-other:$tmp/rel")" ".tools/bin/forge at the pin"
rm -rf "$proj/.tools"

check "$installed" "$(which "$proj" "$tmp/at-other:$tmp/go")" "no reliant: the pin, go installed into the user cache"
[ -x "$installed" ] || fail "no reliant: --which printed $installed but did not build it"
set +e
out=$(cd "$proj" && env -u FORGE_BIN PATH="$tmp/tools:$tmp/at-other" "$script" generate 2>&1)
rc=$?
set -e
check 127 "$rc" "nothing to run: exit status"
case "$out" in *"set FORGE_BIN"*"$pin"*) ;; *) fail "nothing to run: message '$out' names neither FORGE_BIN nor the pin" ;; esac

# A pin that names no published forge: any forge on PATH, never go run.
dev=$tmp/dev
mkdir -p "$dev"
printf 'forge_version: dev\n' >"$dev/forge.yaml"
check "$tmp/at-other/forge" "$(which "$dev" "$tmp/at-other:$tmp/rel")" "dev pin: any forge on PATH"
check "" "$(which "$dev" "$tmp/go" || true)" "dev pin: never go run"

# --machine: any forge, then reliant, never go run.
check "$tmp/at-other/forge" "$(which "$proj" "$tmp/at-other:$tmp/rel" --machine)" "--machine: any forge on PATH"
check "reliant forge" "$(which "$proj" "$tmp/rel:$tmp/go" --machine)" "--machine: reliant forge"
check "" "$(which "$proj" "$tmp/go" --machine || true)" "--machine: never go run"

# Outside any project: the pin of the checkout the script lives in.
mkdir -p "$tmp/outside"
check "$tmp/at-pin/forge" "$(which "$tmp/outside" "$tmp/at-pin")" "outside a project: the script's checkout's pin"

# A reliant like the real one: its own forge is another version, and only a
# command run inside the project goes to the pin, which its hand-off builds
# once into FORGE_PINNED_CACHE (<pin>/<os-arch>/forge) and execs.
mkdir -p "$tmp/handoff"
cat >"$tmp/handoff/reliant" <<EOF
#!/usr/bin/env bash
shift # forge
if [ "\${1:-}" = --version ]; then echo "forge version v0.0.1-embedded (embedded in reliant)"; exit 0; fi
if [ -f forge.yaml ]; then
  b="\$FORGE_PINNED_CACHE/$pin/linux-amd64/forge"
  mkdir -p "\$(dirname "\$b")"
  printf '#!/usr/bin/env bash\nif [ "\${1:-}" = --version ]; then echo "forge version $pin"; exit 0; fi\necho "pinned $pin \$*"\n' >"\$b"
  chmod +x "\$b"
  exec "\$b" "\$@"
fi
echo "embedded v0.0.1 \$*"
EOF
chmod +x "$tmp/handoff/reliant"
cache=$tmp/cache
outside() { # PATH extra, then forge.sh's args: run from outside any project
  local extra=$1
  shift
  (cd "$tmp/outside" && env -u FORGE_BIN FORGE_PINNED_CACHE="$cache" PATH="$tmp/tools:$extra" "$script" "$@" 2>/dev/null)
}
check "embedded v0.0.1 whoami" "$(cd "$tmp/outside" && PATH="$tmp/tools" "$tmp/handoff/reliant" forge whoami)" \
  "the fake runs reliant's own forge outside a project, as reliant does"
check "pinned $pin whoami" "$(outside "$tmp/at-other:$tmp/handoff" whoami)" \
  "outside a project: the pin through reliant (the first run builds it), never reliant's own forge"
check "$cache/$pin/linux-amd64/forge" "$(outside "$tmp/handoff" --which)" "outside a project: reliant's cached build of the pin"
check "reliant forge" "$(cd "$proj" && env -u FORGE_BIN FORGE_PINNED_CACHE="$cache" PATH="$tmp/tools:$tmp/handoff" "$script" --which)" \
  "inside the project: reliant forge"
# reliant's own forge IS the pin: reliant forge from anywhere.
fake "$tmp/rel-at-pin" reliant "$pin"
check "reliant forge" "$(which "$tmp/outside" "$tmp/rel-at-pin")" "outside a project: a reliant whose forge is the pin"
# The pinned build is not where the cache says (its layout moved): never
# reliant's own forge, but go run the pin.
rm -rf "$cache"
sed -i.bak "s|/$pin/linux-amd64/forge|/moved/forge|" "$tmp/handoff/reliant"
check "$installed" \
  "$(outside "$tmp/handoff:$tmp/go" --which)" "outside a project, the pinned build not found: go install, not reliant's own forge"

# Running: forge's arguments pass through, and so does its exit status.
check "$tmp/at-pin/forge lint --quiet" "$(cd "$proj" && env -u FORGE_BIN PATH="$tmp/tools:$tmp/at-pin" "$script" lint --quiet)" "arguments"
check "$tmp/rel/reliant forge generate" "$(cd "$proj" && env -u FORGE_BIN PATH="$tmp/tools:$tmp/rel" "$script" generate)" "reliant forge's arguments"
set +e
(cd "$proj" && env -u FORGE_BIN PATH="$tmp/tools:$tmp/at-pin" "$script" exit3 >/dev/null)
rc=$?
set -e
check 3 "$rc" "forge's exit status"

# Through go install: built once, then run directly, so forge's exit status
# arrives as forge's. Under `go run` every non-zero exit came back as 1 (go
# printing `exit status 2`), and test-flake.sh read forge's 2 "no new or
# edited tests" as a failure (reliant#3243's merge-queue regression).
gorun() { # forge.sh's args, run in the project with only the fake go
  (cd "$proj" && env -u FORGE_BIN PATH="$tmp/tools:$tmp/at-other:$tmp/go" "$script" "$@")
}
rm -rf "$XDG_CACHE_HOME" "$tmp/go.calls"
check "go-installed lint --quiet" "$(gorun lint --quiet)" "go install: arguments"
for want in 2 3; do
  set +e
  gorun "exit$want" >/dev/null 2>&1
  rc=$?
  set -e
  check "$want" "$rc" "go install: forge's exit status $want"
done
check 1 "$(wc -l <"$tmp/go.calls" | tr -d ' ')" "go install: built once, then reused"
check "" "$(find "$XDG_CACHE_HOME" -name '.install.*')" "go install: no scratch directory left behind"
rm -rf "$XDG_CACHE_HOME"
set +e
out=$(FAKE_GO_FAIL=1 gorun generate 2>&1)
rc=$?
set -e
[ "$rc" -ne 0 ] || fail "go install fails: exit status 0"
case "$out" in *"go install"*"failed"*) ;; *) fail "go install fails: message '$out' does not say so" ;; esac
[ ! -e "$installed" ] || fail "go install fails: a binary was cached anyway"

# A released pin (4b): its signed release binary, downloaded once into
# forge's cache of pinned forges, verified against the checksums the npm
# package of that version carries; never a build. A fake curl serves the
# release and the package from $tmp/srv.
released=v1.2.4
relproj=$tmp/relproj
mkdir -p "$relproj/scripts"
printf 'forge_version: %s\n' "$released" >"$relproj/forge.yaml"
cp "$src" "$relproj/scripts/forge.sh"
case "$(uname -s)" in Darwin) goos=darwin ;; *) goos=linux ;; esac
case "$(uname -m)" in aarch64 | arm64) goarch=arm64 ;; *) goarch=amd64 ;; esac
asset=forge_${goos}_${goarch}.tar.gz
srv=$tmp/srv
mkdir -p "$srv/r/download/$released" "$srv/@reliantlabs/forge/-" "$tmp/archive" "$tmp/npm/package/lib"
cat >"$tmp/archive/forge" <<'EOF'
#!/usr/bin/env bash
echo "released $*"
case "${1:-}" in exit3) exit 3 ;; esac
exit 0
EOF
chmod +x "$tmp/archive/forge"
tar -czf "$srv/r/download/$released/$asset" -C "$tmp/archive" forge
sha() { if command -v sha256sum >/dev/null; then sha256sum "$1"; else shasum -a 256 "$1"; fi | awk '{print $1}'; }
digest=$(sha "$srv/r/download/$released/$asset")
zeros=0000000000000000000000000000000000000000000000000000000000000000
signed() { # write the npm package, its release-checksums.txt naming $1
  printf '%s  forge_other_arch.tar.gz\n%s  %s\n' "$zeros" "$1" "$asset" >"$tmp/npm/package/lib/release-checksums.txt"
  tar -czf "$srv/@reliantlabs/forge/-/forge-${released#v}.tgz" -C "$tmp/npm" package
}
signed "$digest"
printf '%s  %s\n' "$digest" "$asset" >"$srv/r/download/$released/checksums.txt"
mkdir -p "$tmp/curl"
cat >"$tmp/curl/curl" <<EOF
#!/usr/bin/env bash
out= url=
while [ \$# -gt 0 ]; do
  case "\$1" in -o) out=\$2; shift 2 ;; *) url=\$1; shift ;; esac
done
echo "\$url" >>"$tmp/curl.calls"
f=$srv/\${url#https://*/}
[ -f "\$f" ] || exit 22
cat "\$f" >"\$out"
EOF
chmod +x "$tmp/curl/curl"
relrun() { # PATH extra, then forge.sh's args, run in the released project
  local extra=$1
  shift
  (cd "$relproj" && env -u FORGE_BIN FORGE_PINNED_CACHE="$relcache" FORGE_REQUIRE_SIGNATURE="${require:-}" \
    FORGE_RELEASE_BASE_URL=https://rel.example/r FORGE_NPM_REGISTRY=https://npm.example \
    PATH="$tmp/tools:$extra" "$relproj/scripts/forge.sh" "$@")
}
relcache=$tmp/release-cache
unsignedbin=$relcache/$released/$goos-$goarch/forge
relbin=$relcache/$released/$goos-$goarch/verified/forge
rm -rf "$relcache" "$tmp/go.calls" "$tmp/curl.calls"
check "$relbin" "$(relrun "$tmp/curl:$tmp/go" --which 2>/dev/null)" "released pin: the release binary in forge's pinned cache"
[ ! -e "$tmp/go.calls" ] || fail "released pin: built with go install: $(cat "$tmp/go.calls")"
calls=$(wc -l <"$tmp/curl.calls" | tr -d ' ')
check "released lint --quiet" "$(relrun "$tmp/curl:$tmp/go" lint --quiet)" "released pin: arguments"
check "$relbin" "$(require=1 relrun "$tmp/curl:$tmp/go" --which)" "strict policy: reuse verified download"
set +e
relrun "$tmp/curl" exit3 >/dev/null 2>&1
rc=$?
set -e
check 3 "$rc" "released pin: forge's exit status"
check "$calls" "$(wc -l <"$tmp/curl.calls" | tr -d ' ')" "released pin: downloaded once, then reused"
check "" "$(find "$relcache" -name '.stage.*')" "released pin: no staging directory left behind"
# Without the npm package: the release's own checksums.txt, with a warning;
# FORGE_REQUIRE_SIGNATURE=1 refuses.
rm -rf "$relcache"
mv "$srv/@reliantlabs" "$tmp/npm-away"
out=$(relrun "$tmp/curl" --which 2>&1 >/dev/null)
case "$out" in *"warning: the checksums signed for $released"*) ;; *) fail "unsigned checksums: no warning in '$out'" ;; esac
[ -x "$unsignedbin" ] || fail "unsigned checksums: not installed"
# Do not clear the cache: strict policy must refuse the existing unsigned
# download, not just refuse a fresh installation.
set +e
out=$(require=1 relrun "$tmp/curl:$tmp/go" --which 2>&1)
rc=$?
set -e
[ "$rc" = 1 ] || fail "FORGE_REQUIRE_SIGNATURE=1 without the npm package: exit $rc, want 1 ($out)"
case "$out" in *"FORGE_REQUIRE_SIGNATURE=1 refuses an unverified forge"*) ;; *) fail "strict policy: no refusal in '$out'" ;; esac
{ [ ! -e "$relbin" ] && [ ! -e "$tmp/go.calls" ]; } || fail "FORGE_REQUIRE_SIGNATURE=1: installed or built anyway"
[ -x "$unsignedbin" ] || fail "strict policy removed the unsigned cache entry"
mv "$tmp/npm-away" "$srv/@reliantlabs"
check "$relbin" "$(require=1 relrun "$tmp/curl" --which 2>/dev/null)" "strict policy: upgrade unsigned cache through verification"
rm -rf "$relcache"
# A download its signed checksum does not match: refused, never built.
signed "$(printf '%s' "$zeros" | tr 0 a)"
set +e
out=$(relrun "$tmp/curl:$tmp/go" --which 2>&1)
rc=$?
set -e
[ "$rc" = 1 ] || fail "checksum mismatch: exit $rc, want 1"
case "$out" in *"sha256 mismatch for $asset"*) ;; *) fail "checksum mismatch: message '$out'" ;; esac
{ [ ! -e "$relbin" ] && [ ! -e "$tmp/go.calls" ]; } || fail "checksum mismatch: installed or built anyway"
signed "$digest"
# No release to download (or no curl): go install, saying why.
out=$(relrun "$tmp/go" lint 2>&1)
case "$out" in *"curl is not installed"*"go-installed lint"*) ;; *) fail "no curl: '$out'" ;; esac
rm -rf "$XDG_CACHE_HOME/reliant-forge" "$tmp/go.calls"
rm "$srv/r/download/$released/$asset"
out=$(relrun "$tmp/curl:$tmp/go" lint 2>&1)
case "$out" in *"could not download"*"go-installed lint"*) ;; *) fail "no release: '$out'" ;; esac
# The pseudo-version pin never downloads.
rm -f "$tmp/curl.calls"
(cd "$proj" && env -u FORGE_BIN PATH="$tmp/tools:$tmp/curl:$tmp/go" "$script" --which >/dev/null 2>&1)
[ ! -e "$tmp/curl.calls" ] || fail "a pseudo-version pin downloaded: $(cat "$tmp/curl.calls")"

echo "PASS: forge.sh"

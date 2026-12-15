#!/usr/bin/env bash
# Hermetic test of the HOTFIX release path (control-plane's rc-train hotfix lane): the
# hotfix gate's record as scripts/release-gate.sh check judges it, release-gate.sh hotfix's
# refusals, scripts/release-tag.sh --hotfix (dry run), scripts/hotfix-bump.sh, and
# release-gate.sh metadata-only (the release-metadata rule rc-train asks), over
# throwaway checkouts whose origin is a local bare repository. git, node and jq are real;
# `go` is a stub that writes the notes and the changelog the bump asks it for.
set -uo pipefail
SRC="$(cd "$(dirname "$0")" && pwd)"
T="$(mktemp -d)"; trap 'rm -rf "$T"' EXIT
fails=0
check() { if [ "$2" = "$3" ]; then echo "ok: $1"; else echo "FAIL: $1 (got '$2', want '$3')"; fails=$((fails + 1)); fi; }

mkdir "$T/bin"
cat >"$T/bin/go" <<'EOF'
#!/usr/bin/env bash
# go run ./tools/releasenotes --version V ... --out F | go run ./tools/docgen/changelog/... DIR MDX
# go list -f '{{.Dir}}' ./<dir>... (the hotfix gate's package selection): each directory.
if [ "$1" = list ]; then shift 3; for d in "$@"; do echo "$PWD/${d#./}"; done; exit 0; fi
case "$2" in
  ./tools/releasenotes) out=""; v=""; while [ $# -gt 0 ]; do case "$1" in --out) out="$2" ;; --version) v="$2" ;; esac; shift; done
    printf 'version: "%s"\ntitle: "hotfix"\nsummary: "s"\nsections:\n  - title: "Fixed"\n    items:\n      - title: "the fix"\n' "$v" >"$out" ;;
  ./tools/docgen/changelog/...) ls "$3" >"$4" ;;
  *) exit 2 ;;
esac
EOF
# `task test -- <pkgs>` (the hotfix gate's test-go step): logged; RG_TEST_TASK_RC fails it.
cat >"$T/bin/task" <<'EOF'
#!/usr/bin/env bash
echo "task $*" >>"$RG_TEST_LOG"; exit "${RG_TEST_TASK_RC:-0}"
EOF
# The npm step's installers, as strict as the real ones about lockfiles:
# `pnpm install --dir <d> --frozen-lockfile ...` refuses a <d> without
# pnpm-lock.yaml, and `npm ci --prefix <d> ...` one without package-lock.json.
# Each logs `<installer> <d> <its other args>` and makes the node_modules the
# step then dates.
cat >"$T/bin/pnpm" <<'EOF'
#!/usr/bin/env bash
d=""; args=(); while [ $# -gt 0 ]; do if [ "$1" = --dir ]; then d="$2"; shift; else args+=("$1"); fi; shift; done
[ -f "$d/pnpm-lock.yaml" ] || { echo "ERR_PNPM_NO_LOCKFILE: no pnpm-lock.yaml in $d" >&2; exit 1; }
mkdir -p "$d/node_modules"; echo "pnpm $d ${args[*]}" >>"$RG_TEST_LOG"
EOF
cat >"$T/bin/npm" <<'EOF'
#!/usr/bin/env bash
[ "$1" = ci ] || exit 2; shift
d=""; args=(); while [ $# -gt 0 ]; do if [ "$1" = --prefix ]; then d="$2"; shift; else args+=("$1"); fi; shift; done
[ -f "$d/package-lock.json" ] || { echo "npm ci: no package-lock.json in $d" >&2; exit 1; }
mkdir -p "$d/node_modules"; touch "$d/node_modules/.package-lock.json"; echo "npm $d ${args[*]}" >>"$RG_TEST_LOG"
EOF
chmod +x "$T/bin/go" "$T/bin/task" "$T/bin/pnpm" "$T/bin/npm"
export PATH="$T/bin:$PATH" GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@t GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@t
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 RELEASE_GATE_PUBLISH=0
# The hotfix gate's runner: its private checkout under $T, the pinned forge stubbed, and
# what its steps were asked to run logged to $RG_TEST_LOG.
export RELEASE_GATE_DIR="$T/rg" FORGE_BIN=/bin/true RG_TEST_LOG="$T/steps.log"

R="$T/reliant"; O="$T/origin.git"
git init -q --bare -b main "$O"
git init -q -b main "$R"
mkdir -p "$R/scripts" "$R/electron" "$R/docs/data/releases"
cp "$SRC/release-gate.sh" "$SRC/release-tag.sh" "$SRC/release-lock.sh" "$SRC/rc-shape.sh" "$SRC/hotfix-bump.sh" "$R/scripts/"
# The merge gate the hotfix gate's merge step runs: logs how it was asked.
printf '#!/usr/bin/env bash\necho "merge-gate MG_REACH=$MG_REACH $*" >>"$RG_TEST_LOG"\n' >"$R/scripts/merge-gate.sh"
pkg() { printf '{\n  "name": "fixture",\n  "version": "%s"\n}\n' "$1" >"$R/electron/package.json"; }
# Prod's release predates part of the pnpm move: electron still installs from
# package-lock.json (npm ci, with its lifecycle scripts), frontends/web from
# pnpm-lock.yaml, and tools/protoc-gen-es does not exist yet.
mkdir -p "$R/frontends/web"
printf '{\n  "name": "web"\n}\n' >"$R/frontends/web/package.json"; echo "lockfileVersion: '9.0'" >"$R/frontends/web/pnpm-lock.yaml"
printf '{\n  "name": "fixture",\n  "version": "1.24.0",\n  "lockfileVersion": 3,\n  "packages": {\n    "": {\n      "version": "1.24.0"\n    }\n  }\n}\n' >"$R/electron/package-lock.json"
pkg 1.24.0; echo changelog >"$R/docs/changelog.mdx"
printf 'version: "v1.24.0"\n' >"$R/docs/data/releases/v1.24.0.yaml"
git -C "$R" add -A; git -C "$R" commit -q -m "chore: release v1.24.0"
git -C "$R" tag v1.24.0
M0="$(git -C "$R" rev-parse HEAD)"
git -C "$R" remote add origin "$O"
# main moves on and declares the next release.
echo next >"$R/next.go"; pkg 1.25.0; git -C "$R" add -A; git -C "$R" commit -q -m "feat: next (#2)"
git -C "$R" push -q origin main --tags

# The hotfix: prod's M0, one pick, then hotfix-bump.sh's commit, on release/v1.24.1-rc.1.
git -C "$R" checkout -q -b hf "$M0"
mkdir -p "$R/pkg/fix"; echo fix >"$R/fix.go"; echo fix >"$R/pkg/fix/fix.go"; git -C "$R" add -A; git -C "$R" commit -q -m "fix: the fix (#3)" -m "RC-Set: v1.24.1-rc.1"
echo "-- hotfix-bump.sh"
(cd "$R" && bash scripts/hotfix-bump.sh v1.24.0) >/dev/null 2>&1; check "a version not above the release HEAD contains is refused" "$?" 1
echo dirty >"$R/dirty"; (cd "$R" && bash scripts/hotfix-bump.sh v1.24.1) >/dev/null 2>&1; check "a dirty checkout is refused" "$?" 1; rm "$R/dirty"
changed="$(cd "$R" && bash scripts/hotfix-bump.sh v1.24.1 2>/dev/null | sort | paste -sd, -)"
check "the bump writes the version, the notes and the changelog, nothing else" "$changed" "docs/changelog.mdx,docs/data/releases/v1.24.1.yaml,electron/package-lock.json,electron/package.json"
check "the version is the hotfix's" "$(node -p "require('$R/electron/package.json').version")" 1.24.1
git -C "$R" add -A; git -C "$R" commit -q -m "chore(release): hotfix v1.24.1" -m "RC-Set: v1.24.1-rc.1"
H="$(git -C "$R" rev-parse HEAD)"
git -C "$R" push -q origin "$H:refs/heads/release/v1.24.1-rc.1"

note() { # <sha> <json>
  git -C "$R" notes --ref=release-gate add -f -m "$2" "$1" 2>/dev/null
  git -C "$R" push -q -f origin refs/notes/release-gate:refs/notes/release-gate
}
gate() { (cd "$R" && bash scripts/release-gate.sh "$@") >"$T/gate.out" 2>&1; local rc=$?; grep -E "release-gate: " "$T/gate.out" | tail -1 >&2; echo $rc; }

echo "-- release-gate.sh check: a hotfix record stands only on a green base"
check "no record at all: 3" "$(gate check "$H")" 3
note "$H" "{\"sha\":\"$H\",\"result\":\"PASS\",\"kind\":\"hotfix\",\"base\":\"$M0\",\"finished\":\"f\",\"steps\":[]}"
check "a passing hotfix gate whose base has no record: 3" "$(gate check "$H")" 3
check "and it says why" "$(grep -c "base $(git -C "$R" rev-parse --short "$M0") is not green" "$T/gate.out")" 1
note "$M0" "{\"sha\":\"$M0\",\"result\":\"PASS\",\"finished\":\"f\",\"steps\":[]}"
check "on a green base: 0" "$(gate check "$H")" 0
note "$H" "{\"sha\":\"$H\",\"result\":\"PASS\",\"kind\":\"hotfix\",\"base\":\"$(git -C "$R" rev-parse origin/main)\",\"finished\":\"f\",\"steps\":[]}"
check "a base that is not its ancestor: 3" "$(gate check "$H")" 3
note "$H" "{\"sha\":\"$H\",\"result\":\"FAIL\",\"kind\":\"hotfix\",\"base\":\"$M0\",\"finished\":\"f\",\"steps\":[{\"name\":\"merge\",\"result\":\"FAIL\"}]}"
check "a red hotfix gate: 1" "$(gate check "$H")" 1
note "$M0" "{\"sha\":\"$M0\",\"result\":\"FAIL\",\"finished\":\"f\",\"steps\":[]}"
note "$H" "{\"sha\":\"$H\",\"result\":\"PASS\",\"kind\":\"hotfix\",\"base\":\"$M0\",\"finished\":\"f\",\"steps\":[]}"
check "on a red base: 3" "$(gate check "$H")" 3

echo "-- release-gate.sh hotfix refuses what is not prod's green plus picks"
check "no base: usage" "$(gate hotfix "$H")" 2
check "a red base" "$(gate hotfix --base "$M0" "$H")" 2
note "$M0" "{\"sha\":\"$M0\",\"result\":\"PASS\",\"finished\":\"f\",\"steps\":[]}"
check "a base that is not an ancestor" "$(gate hotfix --base "$(git -C "$R" rev-parse origin/main)" "$H")" 2
check "the commit itself as its base" "$(gate hotfix --base "$H" "$H")" 2

tag() { (cd "$R" && bash scripts/release-tag.sh "$@" --dry-run) >"$T/tag.out" 2>&1; local rc=$?; grep -E "Error|REFUSING" "$T/tag.out" | head -1 >&2; echo $rc; }
echo "-- release-tag.sh --hotfix"
check "a hotfix version main does not declare: refused without --hotfix" "$(tag v1.24.1 --commit "$H" --rc)" 1
check "with --hotfix: tagged (dry run)" "$(tag v1.24.1 --commit "$H" --rc --hotfix)" 0
check "and its gate was the hotfix record" "$(grep -c 'its hotfix gate passed' "$T/tag.out")" 1
check "--hotfix needs --rc" "$(tag v1.24.1 --commit "$H" --hotfix)" 1
check "a version the RC head does not carry" "$(tag v1.24.2 --commit "$H" --rc --hotfix)" 1
check "a version not above a release it contains" "$(tag v1.23.9 --commit "$H" --rc --hotfix)" 1
check "and it says so" "$(grep -c 'is not above v1.24.0' "$T/tag.out")" 1
git -C "$R" push -q origin ":refs/heads/release/v1.24.1-rc.1"
check "a head of no release branch" "$(tag v1.24.1 --commit "$H" --rc --hotfix)" 1

echo "-- release-gate.sh hotfix runs the narrow gate and records it"
unrecord() { # <sha>: no record of it anywhere
  git -C "$R" notes --ref=release-gate remove --ignore-missing "$1" 2>/dev/null
  git -C "$R" push -q -f origin refs/notes/release-gate:refs/notes/release-gate
  git -C "$R" update-ref -d refs/notes/release-gate-origin 2>/dev/null
  rm -f "$(cd "$R" && cd "$(git rev-parse --git-common-dir)" && pwd)/release-gate/$1.json"
}
show() { (cd "$R" && bash scripts/release-gate.sh show "$1") | jq -r "$2"; }
unrecord "$H"; : >"$RG_TEST_LOG"
check "on a green base: 0" "$(gate hotfix --base "$M0" "$H")" 0
check "recorded as a hotfix gate on its base, every hotfix step passing" \
  "$(show "$H" '[.result, .kind, .base, (.steps | map(.name + ":" + .result) | join(","))] | join(" ")')" "PASS hotfix $M0 npm:PASS,merge:PASS,test-go:PASS"
check "each frontend installed from its own lockfile: npm ci for electron, scripts run" "$(grep -c '^npm electron --no-audit' "$RG_TEST_LOG")" 1
check "pnpm for frontends/web, scripts skipped" "$(grep -c '^pnpm frontends/web install --frozen-lockfile --ignore-scripts' "$RG_TEST_LOG")" 1
check "and nothing for a frontend the release does not have" "$(grep -c 'protoc-gen-es' "$RG_TEST_LOG")" 0
check "the merge gate ran against the base, every dependent included" "$(grep -c "^merge-gate MG_REACH=all --base $M0\$" "$RG_TEST_LOG")" 1
# Both changed packages (the root fix.go and pkg/fix/fix.go), exactly once,
# on the named unit lane. Counting selected tokens misses extra packages.
check "the Go tests ran the packages the picks changed, and no other" \
  "$(grep '^task test ' "$RG_TEST_LOG")" "task test TEST_LANE=unit -- ./. ./pkg/fix"
check "and it is green" "$(gate check "$H")" 0
gate hotfix --base "$M0" "$H" >/dev/null 2>&1
check "the same hotfix gate again: its record is reused" "$(grep -c 'already has a green record' "$T/gate.out")" 1
gate run "$H" >/dev/null 2>&1
check "a full run is not answered by the hotfix record" "$(grep -c 'already has a green record' "$T/gate.out")" 0
unrecord "$H"; : >"$RG_TEST_LOG"
check "a failing step: 1" "$(RG_TEST_TASK_RC=1 gate hotfix --base "$M0" "$H")" 1
check "recorded red, naming the step" "$(show "$H" '[.result, .kind, (.steps | map(.name + ":" + .result) | join(","))] | join(" ")')" "FAIL hotfix npm:PASS,merge:PASS,test-go:FAIL"
check "and check says red" "$(gate check "$H")" 1

echo "-- release-gate.sh metadata-only: the release-metadata rule, as a command"
# control-plane's rc-train asks it whether a set's reliant commit differs from main-gate's
# green only by a release commit: exit 0 + the files | 1 + the first other file | 2 error.
md() { (cd "$R" && bash scripts/release-gate.sh metadata-only "$@") >"$T/md.out" 2>"$T/md.err"; echo $?; }
git -C "$R" checkout -q -b md "$M0"
echo "release notes" >"$R/docs/changelog.mdx"; echo x >"$R/docs/data/releases/v1.24.1.yaml"; echo x >"$R/NOTES.md"; pkg 1.24.1
git -C "$R" add -A; git -C "$R" commit -q -m "chore(release): v1.24.1"; MD1="$(git -C "$R" rev-parse HEAD)"
check "a release commit (notes, changelog, *.md, the electron version) is metadata: 0" "$(md "$M0" "$MD1")" 0
check "and it prints every changed file" "$(paste -sd, "$T/md.out")" "NOTES.md,docs/changelog.mdx,docs/data/releases/v1.24.1.yaml,electron/package.json"
check "the same commit twice: 0, no files" "$(md "$MD1" "$MD1")" 0
check "and prints nothing" "$(wc -c <"$T/md.out")" 0
printf '{\n  "name": "fixture",\n  "version": "1.24.1",\n  "dependencies": {"left-pad": "1"}\n}\n' >"$R/electron/package.json"
git -C "$R" commit -q -am "chore: a dependency"; MD2="$(git -C "$R" rev-parse HEAD)"
check "an electron dependency is not metadata: 1" "$(md "$M0" "$MD2")" 1
check "and it names electron/package.json" "$(cat "$T/md.out")" electron/package.json
check "code is not metadata: 1" "$(md "$M0" "$(git -C "$R" rev-parse origin/main)")" 1
check "and it names the file" "$(cat "$T/md.out")" next.go
check "an unresolvable rev: 2" "$(md "$M0" no-such-rev)" 2
check "one rev only: 2 (usage)" "$(md "$M0")" 2

echo "-- release-gate.sh check: a reused record (rc-train took main-gate's green) stands while it is release metadata"
reused() { note "$1" "{\"sha\":\"$1\",\"result\":\"PASS\",\"kind\":\"reused\",\"reused\":{\"from\":\"$2\"},\"finished\":\"f\",\"steps\":[]}"; }
reused "$MD1" "$M0"
check "release metadata on the green it reused: 0" "$(gate check "$MD1")" 0
check "and it says whose green" "$(grep -c "reuses the main gate's green of $(git -C "$R" rev-parse --short=9 "$M0")" "$T/gate.out")" 1
reused "$MD2" "$M0"
check "more than release metadata since: 3" "$(gate check "$MD2")" 3
check "and it names the file" "$(grep -c 'by more than release metadata (electron/package.json)' "$T/gate.out")" 1
reused "$MD1" "$(git -C "$R" rev-parse origin/main)"
check "naming a commit that is not its ancestor: 3" "$(gate check "$MD1")" 3
reused "$MD1" "$M0"
gate run "$MD1" >/dev/null 2>&1
check "a run is not answered by a reused record" "$(grep -c 'already has a green record' "$T/gate.out")" 0

[ "$fails" -eq 0 ] && echo "all hotfix release cases passed" || { echo "$fails case(s) failed"; exit 1; }

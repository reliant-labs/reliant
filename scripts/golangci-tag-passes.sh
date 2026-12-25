#!/usr/bin/env bash
# golangci-tag-passes.sh — the golangci-lint passes this module's build tags
# need, one line per pass: its --build-tags (comma-joined), then the package
# directories to lint, all sorted:
#
#   e2e ./e2e/stories
#   integration ./internal/credsandbox/gate ./internal/gtm/assetstore
#   replayfixtures ./internal/workflow/runtime/replaytest
#
# so a caller runs each line as
#
#   while read -ra p; do golangci-lint run --build-tags="${p[0]}" "${p[@]:1}"; done
#
# golangci-lint loads no build tags here (.golangci.yml sets no
# run.build-tags), so a file behind `//go:build e2e` is invisible to an
# untagged run: these passes are the rest. scripts/golangci-changed.sh (the
# changed packages, before merge: the merge gate's golangci phase, ci.yml's
# golangci (changed) job and control-plane's pr check) runs the ones over the
# directories its diff changed, after its untagged run. On main the release
# gate's unscoped `forge lint` already lints every tag (forge's golangci lane
# runs one pass per tag beside its default pass: golangci_build_tags.go in the
# pinned forge), so this list is for the changed-package lint alone.
#
# A tag counts when it is the project's own, not the toolchain's (GOOS,
# GOARCH, unix, cgo, race, ignore, tools, go1.N, ...: the list forge lint keeps
# in internal/cli/lint/golangci_build_tags.go), and when it is required, not
# negated: `!e2e && !integration` gates no pass, since the untagged run builds
# that file. Each tag is linted together with every tag it shares a
# //go:build line with (transitively), in one pass over every directory
# holding a file that names any of them, so `a && b` and `a` share one pass
# under a,b, where a pass per tag alone would never build the first file (the
# grouping forge's own scripts/golangci-tag-passes.sh uses, forge#3722). A
# union like that still builds every file each of its tags builds alone, as
# long as no file requires one of its tags and negates another; none does here.
#
# Only the //go:build line above a file's package clause is read (a raw
# string holding one further down is not a constraint). testdata, directories
# the go tool ignores (_x, .x) and nested modules (sdk/go) are not this
# module's packages and are skipped. No tagged file: no output, exit 0.
#
# Self-test: tools/test-affected/ci_golangci_test.go (TestGolangciTagPasses).
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"

nested=$(git ls-files --cached --others --exclude-standard '*/go.mod' | awk -F/ '{ NF--; print }' OFS=/ | paste -sd' ' -)
# Match the changed scope: tracked files and non-ignored untracked files.
listed=$(git grep --untracked --exclude-standard -lE '^//go:build' -- '*.go' ':(exclude,glob)**/testdata/**') || [ $? -eq 1 ] ||
  { echo "golangci-tag-passes: git grep failed" >&2; exit 2; }
files=()
while IFS= read -r f; do [ -n "$f" ] && files+=("$f"); done < <(printf '%s\n' "$listed" |
  awk -F/ -v nested="$nested" '
    BEGIN { n = split(nested, mods, " ") }
    $0 != "" {
      d = $0; sub(/\/?[^\/]*$/, "", d)
      if (("/" d "/") ~ /\/(_[^\/]*|\.[^\/]*)\//) next
      for (i = 1; i <= n; i++) if (d == mods[i] || index(d, mods[i] "/") == 1) next
      print
    }')
[ "${#files[@]}" -gt 0 ] || exit 0

awk '
  BEGIN {
    split("ignore tools cgo gc gccgo unix race msan asan purego boringcrypto " \
      "aix android darwin dragonfly freebsd hurd illumos ios js linux nacl netbsd openbsd plan9 solaris wasip1 windows zos " \
      "386 amd64 amd64p32 arm armbe arm64 arm64be loong64 mips mipsle mips64 mips64le mips64p32 mips64p32le " \
      "ppc ppc64 ppc64le riscv riscv64 s390 s390x sparc sparc64 wasm", t, " ")
    for (i in t) toolchain[t[i]] = 1
  }
  FNR == 1 { done = 0 }
  done { next }
  /^package[ \t]/ { done = 1; nextfile }
  /^\/\/go:build[ \t]/ {
    done = 1
    expr = substr($0, 11)
    while (gsub(/!\([^()]*\)/, " ", expr)) {} # a negated group requires none of its tags
    gsub(/[()]|&&|\|\|/, " ", expr)
    dir = FILENAME; sub(/\/?[^\/]*$/, "", dir); dir = (dir == "" ? "." : "./" dir)
    n = 0
    split(expr, w, " ")
    for (i in w) if (w[i] != "" && w[i] !~ /^!/ && !(w[i] in toolchain) && w[i] !~ /^go1\./) req[++n] = w[i]
    for (i = 1; i <= n; i++) {
      dirs[req[i], dir] = 1
      for (j = 1; j <= n; j++) beside[req[i], req[j]] = 1
    }
    nextfile
  }
  END {
    # Close "beside" transitively, then print one "tags dir" row per pair.
    for (k in beside) { split(k, p, SUBSEP); tag[p[1]] = 1 }
    do {
      grew = 0
      for (a in tag) for (b in tag) if ((a, b) in beside) for (c in tag)
        if (((b, c) in beside) && !((a, c) in beside)) { beside[a, c] = 1; grew = 1 }
    } while (grew)
    for (a in tag) {
      m = 0
      for (b in tag) if ((a, b) in beside) set[++m] = b
      for (i = 2; i <= m; i++) for (j = i; j > 1 && set[j - 1] > set[j]; j--) { s = set[j]; set[j] = set[j - 1]; set[j - 1] = s }
      tags = set[1]; for (i = 2; i <= m; i++) tags = tags "," set[i]
      for (k in dirs) {
        split(k, p, SUBSEP)
        if (p[1] == a) print tags, p[2]
      }
    }
  }' "${files[@]}" | LC_ALL=C sort -u | awk '
    $1 != last { if (NR > 1) print line; last = $1; line = last }
    { line = line " " $2 }
    END { if (NR) print line }'

#!/usr/bin/env bash
# The golangci-lint passes this module's build tags need, one line per pass:
# the directory to run golangci-lint from, its --build-tags (comma-joined),
# then the packages to lint, relative to that directory. All sorted:
#
#   . e2e,ml_serving_e2e ./internal/cli ./internal/cluster
#   pkg e2e,ml_serving_e2e ./kcleval
#   . integration ./internal/cli ./internal/storage
#
# so a caller runs each line as
#
#   while read -ra p; do (cd "${p[0]}" && golangci-lint run --build-tags="${p[1]}" "${p[@]:2}"); done
#
# A package under pkg/ is linted from pkg/, under pkg/.golangci.yml (the root
# config excludes pkg/), as every untagged run does.
#
# golangci-lint loads no build tags here (neither .golangci.yml sets
# run.build-tags), so a file behind `//go:build e2e` is invisible to the
# untagged run; these passes are the rest. scripts/gate.sh lint (main's gate),
# ci.yml's Lint job and scripts/ci-golangci-changed.sh (the changed packages,
# before merge) run them after their untagged runs.
#
# A tag counts when it is a project's own, not the toolchain's (GOOS, GOARCH,
# unix, cgo, race, ignore, go1.N, ...: the list `forge lint` keeps in
# internal/cli/lint/golangci_build_tags.go), and when it is required, not
# negated: `!e2e && !integration` gates no pass, since the untagged run builds
# that file. Each tag is linted together with every tag it shares a
# //go:build line with (transitively), in one pass over every directory
# holding a file that names any of them, so `e2e && ml_serving_e2e` and `e2e`
# share one pass under e2e,ml_serving_e2e (the set `go vet -tags` already
# compiles), where a pass per tag alone would never build the first file. A
# union like that still builds every file each of its tags builds alone, as
# long as no file requires one of its tags and negates another; none does here.
#
# Only the //go:build line above a file's package clause is read (a raw
# string holding one further down is not a constraint). testdata, directories
# the go tool ignores (_x, .x) and nested modules are not this module's
# packages and are skipped.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"

nested=$(git ls-files '*/go.mod' | awk -F/ '{ NF--; print }' OFS=/ | paste -sd' ' -)
mapfile -t files < <(git grep -lE '^//go:build' -- '*.go' ':(exclude,glob)**/testdata/**' |
  awk -F/ -v nested="$nested" '
    BEGIN { n = split(nested, mods, " ") }
    {
      d = $0; sub(/\/?[^\/]*$/, "", d)
      if (("/" d "/") ~ /\/(_[^\/]*|\.[^\/]*)\//) next
      for (i = 1; i <= n; i++) if (d == mods[i] || index(d, mods[i] "/") == 1) next
      print
    }')
((${#files[@]})) || exit 0

awk '
  BEGIN {
    split("ignore cgo gc gccgo unix race msan asan purego boringcrypto tools " \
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
        if (p[1] != a) continue
        if (p[2] == "./pkg" || index(p[2], "./pkg/") == 1) print "pkg", tags, "." substr(p[2], 6)
        else print ".", tags, p[2]
      }
    }
  }' "${files[@]}" | LC_ALL=C sort -u | awk '
    ($1 " " $2) != last { if (NR > 1) print line; last = $1 " " $2; line = last }
    { line = line " " $3 }
    END { if (NR) print line }'

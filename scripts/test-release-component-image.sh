#!/usr/bin/env bash
# Hermetic test of scripts/release-component-image.sh, the steps of the
# workflows that publish forge's component images: tag rejection,
# existing-digest reuse only with the workflow's signature and provenance from
# a run on the tag at its commit (and never signed or attested again), signing
# and provenance verified before anything is attached or pinned, the pin pull
# request for a stable tag only and never open without its hold label, and a
# push whose token is in no command's arguments. Run for every component
# (COMPONENT narrows it to one). Stub docker, cosign, gh and image build, a
# throwaway git remote, and a git wrapper that records every argv; no network.
# shellcheck disable=SC2015 # `a && b || fail`: fail runs when either is false, as meant
set -euo pipefail
if [ -z "${COMPONENT:-}" ]; then
  rc=0
  for c in forge-ml-remediator forge-query forge-dbdrill; do COMPONENT="$c" bash "${BASH_SOURCE[0]}" || rc=1; done
  exit "$rc"
fi
export COMPONENT
case "$COMPONENT" in
forge-ml-remediator) workflow_file=release-ml-remediator.yml pin_var=ML_REMEDIATOR_IMAGE pin_branch=ml-remediator pin_scope=ml ;;
forge-query) workflow_file=release-query-image.yml pin_var=FORGE_QUERY_IMAGE pin_branch=query pin_scope=deploy ;;
forge-dbdrill) workflow_file=release-dbdrill-image.yml pin_var=FORGE_DBDRILL_IMAGE pin_branch=dbdrill pin_scope=db ;;
esac
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
src="$here/release-component-image.sh"
workflow="$here/../.github/workflows/$workflow_file"
command -v jq > /dev/null || { echo "SKIP: jq is not on PATH" >&2; exit 0; }
fx="$(mktemp -d)"
trap 'rm -rf "$fx"' EXIT

token="ghs_forgeTestTokenDoNotLeak0123456789"
image="ghcr.io/reliant-labs/$COMPONENT"
d_old="sha256:$(printf 'a%.0s' $(seq 1 64))"
d_new="sha256:$(printf 'b%.0s' $(seq 1 64))"
unset DOCKER_CONFIG
export GH_TOKEN="$token" GITHUB_REPOSITORY=reliant-labs/forge IMAGE="$image" RUNNER_TEMP="$fx/runner"
export GIT_CONFIG_GLOBAL="$fx/gitconfig" GIT_CONFIG_NOSYSTEM=1 GIT_TERMINAL_PROMPT=0
export GIT_AUTHOR_NAME=F GIT_AUTHOR_EMAIL=f@x.invalid GIT_COMMITTER_NAME=F GIT_COMMITTER_EMAIL=f@x.invalid
: > "$GIT_CONFIG_GLOBAL"
mkdir -p "$fx/bin" "$RUNNER_TEMP"
export REAL_GIT
REAL_GIT="$(command -v git)"
export CALLS="$fx/calls" CREDENTIAL_OUT="$fx/credential"

# Every stub appends "<tool> <argv joined by spaces>" to $CALLS.
cat > "$fx/bin/docker" << 'EOF'
#!/usr/bin/env bash
if [ -n "${DOCKER_CONFIG:-}" ]; then
  echo "anonymous docker $* config=$(ls -A "$DOCKER_CONFIG") token=${GH_TOKEN:-}" >> "$CALLS"
  [ -z "${STUB_ANON_ERR:-}" ] || { echo "$STUB_ANON_ERR" >&2; exit 1; }
  exit 0
fi
echo "docker $*" >> "$CALLS"
case "$*" in
  "buildx imagetools inspect "*"--format"*)
    archs=""
    for a in ${STUB_ARCHS:-amd64 arm64}; do archs="${archs:+$archs,}{\"platform\":{\"architecture\":\"$a\",\"os\":\"linux\"}}"; done
    echo "{\"digest\":\"${STUB_EXISTING:-$STUB_DIGEST}\",\"manifests\":[$archs]}" ;;
  "buildx imagetools inspect "*) [ -n "${STUB_EXISTING:-}" ] ;;
  *) echo "unexpected docker: $*" >&2; exit 90 ;;
esac
EOF
cat > "$fx/bin/cosign" << 'EOF'
#!/usr/bin/env bash
echo "cosign $*" >> "$CALLS"
case "$1" in
  sign) exit "${STUB_SIGN_RC:-0}" ;;
  verify) exit "${STUB_VERIFY_RC:-0}" ;;
  *) echo "unexpected cosign: $*" >&2; exit 90 ;;
esac
EOF
cat > "$fx/bin/gh" << 'EOF'
#!/usr/bin/env bash
echo "gh $*" >> "$CALLS"
case "$1 $2" in
  "attestation verify") exit "${STUB_ATTEST_RC:-0}" ;;
  "release upload") ;;
  "pr create") exit "${STUB_PR_RC:-0}" ;;
  *) echo "unexpected gh: $*" >&2; exit 90 ;;
esac
EOF
cat > "$fx/bin/build" << 'EOF'
#!/usr/bin/env bash
echo "build $*" >> "$CALLS"
echo "building..." >&2
echo "${STUB_BUILD_OUT:-$STUB_DIGEST}"
EOF
# git: record the argv, and for a push ask git, with the same -c options,
# for the credential it would send, so the test sees what the helper yields.
cat > "$fx/bin/git" << 'EOF'
#!/usr/bin/env bash
echo "git $*" >> "$CALLS"
args=("$@")
pre=()
i=0
while [ "$i" -lt "${#args[@]}" ]; do
  case "${args[$i]}" in
    -c | -C) pre+=("${args[$i]}" "${args[$((i + 1))]}"); i=$((i + 2)) ;;
    *) break ;;
  esac
done
if [ "${args[$i]:-}" = push ]; then
  printf 'protocol=https\nhost=github.com\n\n' | "$REAL_GIT" "${pre[@]}" credential fill >> "$CREDENTIAL_OUT" 2>&1 || true
fi
exec "$REAL_GIT" "$@"
EOF
chmod +x "$fx/bin/"*
export PATH="$fx/bin:$PATH" IMAGE_BUILD="$fx/bin/build" STUB_DIGEST="$d_new"
# The executor's inputs in the throwaway remote: its sources under src/.
export IMAGE_INPUTS="src/*.go"

fails=0
fail() { echo "FAIL: $*" >&2; fails=$((fails + 1)); }
# run <want exit: 0 or nonzero> <subcommand args...>: a fresh $GITHUB_OUTPUT
# and call log per run; stderr to $fx/err.
run() {
  local want="$1" rc=0
  shift
  : > "$CALLS"
  : > "$CREDENTIAL_OUT"
  export GITHUB_OUTPUT="$fx/output"
  : > "$GITHUB_OUTPUT"
  (cd "$fx/work" && bash "$src" "$@") > "$fx/out" 2> "$fx/err" || rc=$?
  if [ "$want" = 0 ] && [ "$rc" != 0 ]; then fail "$* exited $rc: $(cat "$fx/err")"; fi
  if [ "$want" != 0 ] && [ "$rc" = 0 ]; then fail "$* succeeded, want a refusal"; fi
  return 0
}
called() { grep -q -- "$1" "$CALLS"; }
output() { grep -qxF -- "$1" "$GITHUB_OUTPUT"; }

# A remote whose main holds an unpinned kcl/base.k and the executor's
# source, tagged v1.2.3, and the release's checkout.
"$REAL_GIT" init -q --bare "$fx/origin.git"
"$REAL_GIT" -C "$fx/origin.git" symbolic-ref HEAD refs/heads/main
"$REAL_GIT" init -q -b main "$fx/seed"
mkdir -p "$fx/seed/kcl" "$fx/seed/src"
printf '# base\n%s: str = ""\n' "$pin_var" > "$fx/seed/kcl/base.k"
printf 'package main\n' > "$fx/seed/src/main.go"
echo v1.2.3 > "$fx/seed/VERSION"
"$REAL_GIT" -C "$fx/seed" add -A
"$REAL_GIT" -C "$fx/seed" commit -q -m base
"$REAL_GIT" -C "$fx/seed" push -q "$fx/origin.git" main
# release <tag> [<file> <content>]: commit the change (if any) on the seed's
# main, push it, and tag it as a release.
release() {
  if [ $# -ge 3 ]; then
    printf '%s\n' "$3" > "$fx/seed/$2"
    "$REAL_GIT" -C "$fx/seed" commit -q -am "change $2 for $1"
    "$REAL_GIT" -C "$fx/seed" push -q "$fx/origin.git" HEAD:main
  fi
  "$REAL_GIT" -C "$fx/seed" tag "$1"
  "$REAL_GIT" -C "$fx/seed" push -q "$fx/origin.git" "refs/tags/$1"
}
release v1.2.3
# The clone carries the v1.2.3 tag release pushed.
"$REAL_GIT" clone -q "file://$fx/origin.git" "$fx/work"
commit="$("$REAL_GIT" -C "$fx/work" rev-parse HEAD)"
origin_has() { "$REAL_GIT" -C "$fx/origin.git" rev-parse -q --verify "refs/heads/$1" > /dev/null; }

# 1. tag: vX.Y.Z[-pre], the v optional; anything else is refused.
run 0 tag 1.2.3
output tag=v1.2.3 && output prerelease=false || fail "tag 1.2.3: $(cat "$fx/output")"
run 0 tag v1.2.3-rc.1
output tag=v1.2.3-rc.1 && output prerelease=true || fail "tag v1.2.3-rc.1: $(cat "$fx/output")"
for bad in "" "v" "v1.2" "latest" "v1.2.3 " "v1.2.3; touch $fx/pwned" $'v1.2.3\nv9.9.9' "v1.2.3-" "refs/tags/v1.2.3"; do
  run 1 tag "$bad"
  [ ! -s "$GITHUB_OUTPUT" ] || fail "tag '$bad' wrote outputs: $(cat "$GITHUB_OUTPUT")"
  grep -q 'version must look like vX.Y.Z' "$fx/err" || fail "tag '$bad' refusal does not say why: $(cat "$fx/err")"
done
[ ! -e "$fx/pwned" ] || fail "a tag ran a command"

# 2. push: an existing tag's digest is reused, never rebuilt, and only when
#    it already carries this workflow's signature and provenance from a run
#    on the tag at the tag's commit (built=false: the workflow neither signs
#    nor attests it); otherwise nothing is output and the step fails. A new
#    one is built and its digest printed (built=true); a non-digest is
#    refused; a bad tag is refused before anything runs.
STUB_EXISTING="$d_old" run 0 push v1.2.3
output "digest=$d_old" && output "ref=$image:v1.2.3@$d_old" && output built=false || fail "existing digest not reused: $(cat "$fx/output")"
! called '^build' || fail "an existing image was rebuilt"
grep -q 'never replaced' "$fx/err" || fail "reuse is not reported"
called "^cosign verify $image@$d_old --certificate-identity https://github.com/reliant-labs/forge/.github/workflows/$workflow_file@refs/tags/v1.2.3 --certificate-oidc-issuer https://token.actions.githubusercontent.com --certificate-github-workflow-sha $commit\$" \
  || fail "a reused digest's signature is not tied to the tag's run and commit: $(cat "$CALLS")"
called "^gh attestation verify oci://$image@$d_old --repo reliant-labs/forge --signer-workflow reliant-labs/forge/.github/workflows/$workflow_file --source-ref refs/tags/v1.2.3 --source-digest $commit --deny-self-hosted-runners\$" \
  || fail "a reused digest's provenance is not tied to the tag's run and commit: $(cat "$CALLS")"
! called '^cosign sign' || fail "push signed a reused digest"
for stub in STUB_VERIFY_RC STUB_ATTEST_RC; do
  export "$stub=1"
  STUB_EXISTING="$d_old" run 1 push v1.2.3
  unset "$stub"
  [ ! -s "$GITHUB_OUTPUT" ] || fail "$stub: a reused digest of unknown origin was output: $(cat "$GITHUB_OUTPUT")"
  grep -q 'not built by this release' "$fx/err" || fail "$stub: the refusal does not say why: $(cat "$fx/err")"
  ! called '^build' || fail "$stub: a published digest was rebuilt"
done
# A tag the checkout does not hold cannot be tied to a commit: refused.
STUB_EXISTING="$d_old" run 1 push v1.2.4
[ ! -s "$GITHUB_OUTPUT" ] || fail "an existing digest of an unknown tag was output"
grep -q 'not in this checkout' "$fx/err" || fail "unknown tag: $(cat "$fx/err")"
run 0 push v1.2.3
output "digest=$d_new" && output "ref=$image:v1.2.3@$d_new" && output built=true || fail "built digest not printed: $(cat "$fx/output")"
called "^build --push v1.2.3 $image\$" || fail "build not called with the tag and image: $(cat "$CALLS")"
STUB_BUILD_OUT="pushed!" run 1 push v1.2.3
grep -q 'no digest' "$fx/err" || fail "a build without a digest is not refused"
[ ! -s "$GITHUB_OUTPUT" ] || fail "a build without a digest wrote outputs"
run 1 push "v1.2.3;x"
[ ! -s "$CALLS" ] || fail "an invalid tag reached docker or the build: $(cat "$CALLS")"

# 3. sign: cosign signs the digest; a bad digest or a failed signature fails.
run 0 sign "$d_new"
called "^cosign sign --yes $image@$d_new\$" || fail "sign: $(cat "$CALLS")"
run 1 sign "latest"
[ ! -s "$CALLS" ] || fail "a non-digest reached cosign"
STUB_SIGN_RC=1 run 1 sign "$d_new"

# 4. finish: no signature, no provenance or a missing platform attaches and
#    pins nothing.
ref="$image:v1.2.3@$d_new"
nothing_published() {
  ! called '^gh release upload' || fail "$1: the digest was attached"
  ! called '^gh pr create' || fail "$1: a pin pull request was opened"
  ! called '^git .*push' || fail "$1: a pin branch was pushed"
  ! origin_has release/$pin_branch-v1.2.3 || fail "$1: the pin branch exists"
}
STUB_VERIFY_RC=1 run 1 finish v1.2.3 "$ref" false
nothing_published "an unsigned image"
grep -q 'no signature' "$fx/err" || fail "unsigned: $(cat "$fx/err")"
called "^cosign verify $image@$d_new --certificate-identity-regexp .*${workflow_file%.yml}" || fail "verify did not pin the signer identity: $(cat "$CALLS")"
STUB_ATTEST_RC=1 run 1 finish v1.2.3 "$ref" false
nothing_published "an image without provenance"
grep -q 'build provenance' "$fx/err" || fail "no provenance: $(cat "$fx/err")"
called "^gh attestation verify oci://$image@$d_new --repo reliant-labs/forge --deny-self-hosted-runners" || fail "attestation verify: $(cat "$CALLS")"
STUB_ARCHS=amd64 run 1 finish v1.2.3 "$ref" false
nothing_published "an image without arm64"
# A ref for another tag or image is refused before anything runs.
run 1 finish v1.2.3 "$image:v9.9.9@$d_new" false
[ ! -s "$CALLS" ] || fail "a mismatched ref reached a tool"
run 1 finish v1.2.3 "evil.io/x:v1.2.3@$d_new" false
run 1 finish v1.2.3 "$ref" maybe

# 5. A prerelease is verified and attached, never pinned.
run 0 finish v1.2.3-rc.1 "$image:v1.2.3-rc.1@$d_new" true
called "^gh release upload v1.2.3-rc.1 --repo reliant-labs/forge $RUNNER_TEMP/$COMPONENT.digest\$" || fail "prerelease not attached: $(cat "$CALLS")"
[ "$(cat "$RUNNER_TEMP/$COMPONENT.digest")" = "$image:v1.2.3-rc.1@$d_new" ] || fail "digest file"
! called '^gh pr create' && ! called '^git ' || fail "a prerelease was pinned: $(cat "$CALLS")"

# 6. A stable tag is verified, attached, then pinned: the pin branch carries
#    the digest in kcl/base.k and a fix(ml) pull request is opened. The push
#    URL holds no credential, the token is in no command's arguments, and the
#    credential helper hands git the token from the environment.
IMAGE_REMOTE="file://$fx/origin.git" run 0 finish v1.2.3 "$ref" false
called '^gh release upload v1.2.3 ' || fail "stable not attached"
origin_has release/$pin_branch-v1.2.3 || fail "the pin branch was not pushed"
pinned="$("$REAL_GIT" -C "$fx/origin.git" show release/$pin_branch-v1.2.3:kcl/base.k)"
grep -qxF "$pin_var: str = \"$ref\"" <<< "$pinned" || fail "kcl/base.k not pinned: $pinned"
called "^gh pr create --repo reliant-labs/forge --base main --head release/$pin_branch-v1.2.3 --title fix($pin_scope): pin the $COMPONENT image of v1.2.3" || fail "pin PR: $(cat "$CALLS")"
[ "$(grep -n '^gh ' "$CALLS" | grep -m1 'release upload' | cut -d: -f1)" -lt "$(grep -n '^gh ' "$CALLS" | grep -m1 'pr create' | cut -d: -f1)" ] || fail "pinned before attaching"
grep -E '^git .* push ' "$CALLS" | grep -qE " file://$fx/origin.git HEAD:refs/heads/release/$pin_branch-v1.2.3\$" || fail "push URL: $(grep push "$CALLS")"
! grep -qF "$token" "$CALLS" || fail "the token is in a command's arguments: $(grep -F "$token" "$CALLS")"
! grep -E '^git .* push ' "$CALLS" | grep -q '@github.com' || fail "the push URL carries credentials"
grep -qxF "password=$token" "$CREDENTIAL_OUT" && grep -qxF "username=x-access-token" "$CREDENTIAL_OUT" \
  || fail "the credential helper does not supply the token: $(cat "$CREDENTIAL_OUT")"
# It is opened held, and says what ends the hold and what the registry serves
# to a caller with no credentials.
called "^gh pr create .* --label hold --body " || fail "the pin PR is not held: $(cat "$CALLS")"
# shellcheck disable=SC2016 # Markdown, not a command
called '^`hold` stays until the image has been pulled by digest without signing in, for linux/amd64 and linux/arm64' || fail "the pin PR does not say what ends its hold"
called "^anonymous docker buildx imagetools inspect $ref config= token=\$" || fail "the pull check is not anonymous: $(cat "$CALLS")"
called 'the image can be pulled without signing in\.$' || fail "public image: $(cat "$CALLS")"
if [ "$COMPONENT" = forge-ml-remediator ]; then
  called '^Merging this turns the remediation executor on by default' || fail "the ML pin does not say what it turns on"
else
  ! called 'remediation executor' || fail "the pin names the ML executor"
fi
# drop_pin: the pin branch goes, so the same tag can be pinned again.
drop_pin() { "$REAL_GIT" -C "$fx/origin.git" update-ref -d "refs/heads/release/$pin_branch-v1.2.3"; }
for answer in "403 Forbidden|the image is private: an organization owner has to make it public first" "$ref: 403: dial tcp: i/o timeout|is not known, the registry did not answer"; do
  drop_pin
  STUB_ANON_ERR="${answer%%|*}" IMAGE_REMOTE="file://$fx/origin.git" run 0 finish v1.2.3 "$ref" false
  called "${answer#*|}" || fail "${answer%%|*}: $(cat "$CALLS")"
done
# gh labels a pull request after it opened it: when either fails, the step
# fails and the pin branch is gone, which closes what was opened.
drop_pin
STUB_PR_RC=1 IMAGE_REMOTE="file://$fx/origin.git" run 1 finish v1.2.3 "$ref" false
called '^gh pr create .* --label hold ' || fail "no held pin PR was tried"
! origin_has release/$pin_branch-v1.2.3 || fail "a pin without its hold label stays open"
grep -q 'not opened with its hold label' "$fx/err" || fail "a failed label does not say so: $(cat "$fx/err")"
IMAGE_REMOTE="file://$fx/origin.git" run 0 finish v1.2.3 "$ref" false
origin_has release/$pin_branch-v1.2.3 || fail "the retry did not push the pin branch"
# The helper is the token's only way in: without GH_TOKEN the pin is refused.
GH_TOKEN="" IMAGE_REMOTE="file://$fx/origin.git" run 1 finish v1.2.4 "$image:v1.2.4@$d_new" false
! origin_has release/$pin_branch-v1.2.4 || fail "pinned without GH_TOKEN"

# 7. A re-run against a main that already pins the digest opens nothing.
"$REAL_GIT" -C "$fx/seed" pull -q "$fx/origin.git" release/$pin_branch-v1.2.3
"$REAL_GIT" -C "$fx/seed" push -q "$fx/origin.git" HEAD:main
IMAGE_REMOTE="file://$fx/origin.git" run 0 finish v1.2.3 "$ref" false
grep -q 'already pins' "$fx/err" || fail "re-run: $(cat "$fx/err")"
! called '^gh pr create' || fail "a re-run opened a second pin PR"

# 9. Two successive pin-only releases open no pin: v1.2.4 is main once the
#    v1.2.3 pin merged plus its version stamp, v1.2.5 the next stamp; neither
#    changes an executor input, so merging a pin never causes another. Both
#    still attach their digest. v1.2.6 changes the executor and is pinned.
release v1.2.4 VERSION v1.2.4
IMAGE_REMOTE="file://$fx/origin.git" run 0 finish v1.2.4 "$image:v1.2.4@$d_new" false
grep -q 'v1.2.4 changes no image input since v1.2.3' "$fx/err" || fail "pin-only v1.2.4: $(cat "$fx/err")"
called '^gh release upload v1.2.4 ' || fail "pin-only v1.2.4 was not attached"
! called '^gh pr create' && ! origin_has release/$pin_branch-v1.2.4 || fail "pin-only v1.2.4 opened a pin: $(cat "$CALLS")"
release v1.2.5 VERSION v1.2.5
IMAGE_REMOTE="file://$fx/origin.git" run 0 finish v1.2.5 "$image:v1.2.5@$d_new" false
grep -q 'v1.2.5 changes no image input since v1.2.3' "$fx/err" || fail "pin-only v1.2.5: $(cat "$fx/err")"
! called '^gh pr create' && ! origin_has release/$pin_branch-v1.2.5 || fail "pin-only v1.2.5 opened a pin: $(cat "$CALLS")"
release v1.2.6 src/main.go 'package main // changed'
IMAGE_REMOTE="file://$fx/origin.git" run 0 finish v1.2.6 "$image:v1.2.6@$d_new" false
origin_has release/$pin_branch-v1.2.6 || fail "an executor change was not pinned: $(cat "$fx/err")"
called "^gh pr create --repo reliant-labs/forge --base main --head release/$pin_branch-v1.2.6 " || fail "v1.2.6 pin PR: $(cat "$CALLS")"

# 8. The workflow runs these steps, in this order, and nothing inline: sign,
#    then the provenance attestation, then finish (verify, attach, pin). No
#    run line names a token-bearing URL.
order="$(grep -vE '^ *#' "$workflow" | grep -E 'release-component-image\.sh" (tag|push|sign|finish)|attest-build-provenance' | sed -E 's/.*(tag|push|sign|finish) ".*/\1/; s/.*attest-build-provenance.*/attest/' | tr '\n' ' ')"
[ "$order" = "tag push sign attest finish " ] || fail "workflow step order: '$order'"
# Sign and attest run only for a digest this run built: a reused one is never
# certified anew. cosign is installed before the push step that verifies a
# reused digest.
steps="$(awk '/^      - /{ if (s != "") print s; s = "" } { s = s " " $0 } END { print s }' "$workflow")"
for pat in 'release-component-image.sh" sign' 'attest-build-provenance'; do
  grep -F -- "$pat" <<< "$steps" | grep -qF "if: steps.push.outputs.built == 'true'" \
    || fail "the workflow's '$pat' step runs for a reused digest"
done
# The push step verifies a reused digest's provenance with gh, so it carries
# GH_TOKEN (gh refuses to run unauthenticated on a clean runner).
# shellcheck disable=SC2016 # the workflow's literal expression
grep -F -- 'release-component-image.sh" push' <<< "$steps" | grep -qF 'GH_TOKEN: ${{ github.token }}' \
  || fail "the push step, which runs gh attestation verify on a reused digest, has no GH_TOKEN"
[ "$(grep -nE 'cosign-installer|release-component-image\.sh" push' "$workflow" | grep -v '^[0-9]*: *#' | head -1 | grep -c cosign-installer)" = 1 ] \
  || fail "cosign is installed after the push step that verifies a reused digest"
! grep -nE 'x-access-token|@github\.com|GH_TOKEN\}?@|cosign (sign|verify)|gh (release|pr|attestation)|git push' "$workflow" | grep -v '^[0-9]*: *#' \
  || fail "the workflow runs a release step inline instead of through scripts/release-component-image.sh"

[ "$fails" = 0 ] || { echo "$fails failure(s)" >&2; exit 1; }
echo "ok: release-component-image.sh ($COMPONENT)"

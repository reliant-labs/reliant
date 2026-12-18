package codemod

import (
	"crypto/sha256"
	"encoding/hex"

	"golang.org/x/mod/semver"

	"github.com/reliant-labs/forge/internal/generator"
)

// templatefix_githooks.go — the template fixes to the git hooks forge writes
// into .githooks/. Like the rest of the DX set they are written by `forge
// project new` alone (generator.generateGitHooks), so a fix to one reaches an
// existing project only through a codemod.
//
// Each fix to .githooks/pre-push replaces a hook an earlier forge wrote,
// recognised by its exact bytes (prePushHookOldRenders), with today's, which
// carries every fix since. An older fix rewrites only the renders that predate
// it; the newest lists a forge hook it cannot recognise (an edited one), so an
// edited hook is listed once, with what today's hook adds.

func init() {
	registerTemplateFix(templateFix{
		name:    "pre-push-pushed-refs",
		version: "v1.24.0",
		short:   "Let the scaffolded pre-push hook push a ref whose commits the remote already has (a release tag), and find `reliant forge`",
		long: `Replace an unedited .githooks/pre-push with forge's current hook.

The pre-push hook refused every pushed ref that was not the checked-out
commit, before asking whether the ref brought anything new: pushing a release
tag on a commit main had already pushed ('git push origin v1.2.0' a commit
later) failed. It also ran a bare 'forge', which under Reliant is absent or a
stale 'go install'.

Since v1.19.0 the hook lets through a ref whose commits the destination's
remote-tracking refs already have (they were gated when pushed), and lints
with $FORGE_BIN, else forge on PATH, else 'reliant forge', refusing the push
when it finds none.

This replaces .githooks/pre-push when it is byte for byte a hook a forge
before v1.19.0 wrote. A forge hook that was edited is listed by
pre-push-pinned-forge, which carries this fix too. A hook the project wrote
itself is left alone.`,
		candidates: globCandidates(".githooks/pre-push"),
		rewrite:    rewritePrePushHookPushedRefs,
	})
	registerTemplateFix(templateFix{
		name:    "pre-push-pinned-forge",
		version: "v1.37.0",
		short:   "Make the scaffolded pre-push hook lint with the forge the project pins (scripts/forge.sh), not whichever forge is on PATH",
		long: `Replace an unedited .githooks/pre-push with forge's current hook.

The pre-push hook linted with $FORGE_BIN, else the forge on PATH, else
'reliant forge'. The forge on PATH is whichever one was installed last: a
local build older than the project's pin linted with old rules, or refused a
forge.yaml key the pin added before it could hand the command to the pin
('unknown key "features.runbooks"' under a v1.36.0 pin), and the push failed.

Since v1.37.0 the hook runs scripts/forge.sh when the project has it, as the
Taskfile's FORGE does: the forge forge.yaml's forge_version names, fetched
once. $FORGE_BIN still wins, and 'reliant forge' (which hands every command to
the pin itself) still runs when no forge is on PATH.

This replaces .githooks/pre-push when it is byte for byte a hook an earlier
forge wrote. A forge hook that was edited (or predates v1.0.16) is listed:
delete it and run 'forge project rescaffold .githooks/pre-push'. A hook the
project wrote itself is left alone.`,
		candidates: globCandidates(".githooks/pre-push"),
		rewrite:    rewritePrePushHook,
	})
}

// prePushHookOldRenders is the sha256 of each .githooks/pre-push an earlier
// forge wrote, which these fixes replace whole, mapped to the first release
// that wrote it.
var prePushHookOldRenders = map[string]string{
	// v1.0.16 to v1.18: the hook that lints only what the push changes
	// (forge#1761), refusing every ref that is not HEAD.
	"4ed9ccc50864fe372498303333a3aa359707caf74c3722cf254c8a7d6d154702": "v1.0.16",
	// v1.19.0 to v1.36: lets a pushed ref through, lints with $FORGE_BIN,
	// else forge on PATH, else reliant forge.
	"af89f43cfe744f2dcd15925ef33b5ec8dda5afaa56eb2c98f7c3b2d8eb46c348": "v1.19.0",
}

// prePushHookRender reports which release first wrote src, when src is a
// pre-push hook an earlier forge wrote, unedited.
func prePushHookRender(src []byte) (since string, ok bool) {
	sum := sha256.Sum256(src)
	since, ok = prePushHookOldRenders[hex.EncodeToString(sum[:])]
	return since, ok
}

// rewritePrePushHookPushedRefs replaces a hook from before v1.19.0, which
// refuses a release tag on a pushed commit. A later render already lets it
// through, and an edited hook is pre-push-pinned-forge's to list.
func rewritePrePushHookPushedRefs(_ string, src []byte) (out []byte, note, next string) {
	if since, ok := prePushHookRender(src); ok && semver.Compare(since, "v1.19.0") < 0 {
		return []byte(generator.PrePushHook), "replaced forge's " + since + "+ pre-push hook with today's: a ref whose commits the remote has goes through, and it lints with the forge the project pins", ""
	}
	return nil, "", ""
}

func rewritePrePushHook(_ string, src []byte) (out []byte, note, next string) {
	current := generator.PrePushHook
	if string(src) == current || !generator.IsForgeManagedGitHook(src) {
		return nil, "", ""
	}
	if since, ok := prePushHookRender(src); ok {
		return []byte(current), "replaced forge's " + since + "+ pre-push hook with today's: it lints with the forge the project pins (scripts/forge.sh), not whichever forge is on PATH", ""
	}
	return nil, "", "forge's pre-push hook, edited or older than v1.0.16, lints with whichever forge is on PATH rather than the one the project pins: " +
		"delete it and run `forge project rescaffold .githooks/pre-push` (then re-apply your edits)"
}

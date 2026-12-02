package codemod

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/reliant-labs/forge/internal/generator"
)

// templatefix_githooks.go — the template fixes to the git hooks forge writes
// into .githooks/. Like the rest of the DX set they are written by `forge
// project new` alone (generator.generateGitHooks), so a fix to one reaches an
// existing project only through a codemod.

func init() {
	registerTemplateFix(templateFix{
		name:    "pre-push-pushed-refs",
		version: "v1.15.0",
		short:   "Let the scaffolded pre-push hook push a ref whose commits the remote already has (a release tag), and find `reliant forge`",
		long: `Replace an unedited .githooks/pre-push with forge's current hook.

The pre-push hook refused every pushed ref that was not the checked-out
commit, before asking whether the ref brought anything new: pushing a release
tag on a commit main had already pushed ('git push origin v1.2.0' a commit
later) failed. It also ran a bare 'forge', which under Reliant is absent or a
stale 'go install'.

Since v1.15.0 the hook lets through a ref whose commits the destination's
remote-tracking refs already have (they were gated when pushed), and lints
with $FORGE_BIN, else forge on PATH, else 'reliant forge', refusing the push
when it finds none.

This replaces .githooks/pre-push when it is byte for byte a hook an earlier
forge wrote. A forge hook that was edited (or predates v1.0.16) is listed:
delete it and run 'forge project rescaffold .githooks/pre-push'. A hook the
project wrote itself is left alone.`,
		candidates: globCandidates(".githooks/pre-push"),
		rewrite:    rewritePrePushHook,
	})
}

// prePushHookOldRenders is the sha256 of each .githooks/pre-push an earlier
// forge wrote, which this fix replaces whole.
var prePushHookOldRenders = map[string]string{
	// v1.0.16 to v1.14: the hook that lints only what the push changes
	// (forge#1761), refusing every ref that is not HEAD.
	"4ed9ccc50864fe372498303333a3aa359707caf74c3722cf254c8a7d6d154702": "v1.0.16",
}

func rewritePrePushHook(_ string, src []byte) (out []byte, note, next string) {
	current := generator.PrePushHook
	if string(src) == current || !generator.IsForgeManagedGitHook(src) {
		return nil, "", ""
	}
	sum := sha256.Sum256(src)
	if since, ok := prePushHookOldRenders[hex.EncodeToString(sum[:])]; ok {
		return []byte(current), "replaced forge's " + since + "+ pre-push hook with today's: a ref whose commits the remote has goes through, and it finds reliant forge", ""
	}
	return nil, "", "forge's pre-push hook, edited or older than v1.0.16, refuses a release tag on a pushed commit and runs a bare `forge`: " +
		"delete it and run `forge project rescaffold .githooks/pre-push` (then re-apply your edits)"
}

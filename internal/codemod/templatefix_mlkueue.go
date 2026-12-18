package codemod

import (
	"regexp"
)

// templatefix_mlkueue.go — the fix to the Kueue values `forge ml discover`
// proposed (and the deploy/training skill taught) before v1.34.0. They are
// the project's once written to deploy/kcl/<env>/ml.k, so only a codemod
// reaches them.

func init() {
	registerTemplateFix(templateFix{
		name:    "ml-kueue-wait-for-pods-ready",
		version: "v1.34.0",
		short:   "Drop waitForPodsReady.enable from the tested Kueue values: Kueue 0.21 refuses it and its controller crash-loops",
		long: `Remove 'enable = True' from a Kueue Install's waitForPodsReady values.

forge's tested Kueue chart (0.21.0) reads its manager config as
config.kueue.x-k8s.io/v1beta2, whose WaitForPodsReady has no 'enable' field:
the block's presence turns it on. 'forge ml discover' proposed, and the
deploy/training skill showed, waitForPodsReady = {enable = True, ...}, which
the 0.21 controller rejects as an unknown field and crash-loops on.

This drops 'enable = True' from every waitForPodsReady block in the env KCL
(deploy/kcl/<env>/*.k), commented-out proposals included. A block with
'enable = False' is listed, not rewritten: it meant "off", which in 0.21 is
no block at all.`,
		candidates: globCandidates("deploy/kcl/*/*.k"),
		rewrite:    rewriteMLKueueWaitForPodsReady,
	})
}

var (
	kueueWaitEnableTrue  = regexp.MustCompile(`(waitForPodsReady\s*=\s*\{\s*)enable\s*=\s*True\s*,\s*`)
	kueueWaitEnableFalse = regexp.MustCompile(`waitForPodsReady\s*=\s*\{[^}]*\benable\s*=\s*False`)
)

func rewriteMLKueueWaitForPodsReady(_ string, src []byte) (out []byte, note, next string) {
	if kueueWaitEnableFalse.Match(src) {
		next = "waitForPodsReady sets enable = False, which Kueue 0.21 refuses: delete the waitForPodsReady block to turn it off"
	}
	if !kueueWaitEnableTrue.Match(src) {
		return nil, "", next
	}
	return kueueWaitEnableTrue.ReplaceAll(src, []byte("${1}")),
		"dropped waitForPodsReady.enable, which Kueue 0.21 refuses (the block turns it on)", next
}

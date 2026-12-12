// Copyright (c) 2025 Reliant Labs
package secretexec

import reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"

// PrepareToProto is what Describe reported, as `reliant secret exec` sends it
// to SecretExecService (no key: the CLI keeps its own).
func PrepareToProto(p PrepareResponse) *reliantv1.SecretExecPrepare {
	out := &reliantv1.SecretExecPrepare{
		ArgvSha256: p.ArgvSHA256, Argv0Resolved: p.Argv0Resolved, ScriptSha256: p.ScriptSHA256,
		InCheckout: p.InCheckout, Head: p.Head, Dirty: p.Dirty, Diff: p.Diff, DiffTruncated: p.DiffTruncated,
	}
	for _, f := range p.Files {
		out.Files = append(out.Files, &reliantv1.SecretExecFile{ArgvIndex: int32(f.ArgvIndex), Path: f.Path, Sha256: f.SHA256}) //nolint:gosec // an argv index, bounded by the argv limit
	}
	return out
}

// PrepareFromProto is PrepareToProto's inverse.
func PrepareFromProto(p *reliantv1.SecretExecPrepare) PrepareResponse {
	out := PrepareResponse{
		ArgvSHA256: p.GetArgvSha256(), Argv0Resolved: p.GetArgv0Resolved(), ScriptSHA256: p.GetScriptSha256(),
		InCheckout: p.GetInCheckout(), Head: p.GetHead(), Dirty: p.GetDirty(), Diff: p.GetDiff(), DiffTruncated: p.GetDiffTruncated(),
	}
	for _, f := range p.GetFiles() {
		out.Files = append(out.Files, PreparedFile{ArgvIndex: int(f.GetArgvIndex()), Path: f.GetPath(), SHA256: f.GetSha256()})
	}
	return out
}

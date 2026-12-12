// Copyright (c) 2025 Reliant Labs
package approval

import (
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// A secret-use card (an agent's run_with_secrets call) lets one exact
// command run with stored secrets in its environment. It is approved only on
// its own, never with others in a batch, and only by a person in the Reliant
// app (auth.RequireApprovalDecider; never through Reliant Engine).

// ReasonSecretUseApprovedAlone is the error reason for approving a
// secret-use card in a batch: it is approved only on its own.
const ReasonSecretUseApprovedAlone = "secret_use_approved_alone"

// secretUseToProto is the typed card of a secret use. Names only: the
// approval never holds a value.
<<<<<<< HEAD
func secretUseToProto(u *core.SecretUse) *reliantv1.SecretUse { return u.Proto() }
=======
func secretUseToProto(u *core.SecretUse) *reliantv1.SecretUse {
	out := &reliantv1.SecretUse{
		Argv:                 u.Argv,
		WorkingDir:           u.WorkingDir,
		MachineName:          u.MachineName,
		DaemonId:             u.DaemonID,
		ArgvSha256:           u.ArgvSHA256,
		ScriptSha256:         u.ScriptSHA256,
		Head:                 u.Head,
		Dirty:                u.Dirty,
		Diff:                 u.Diff,
		DiffTruncated:        u.DiffTruncated,
		Credentials:          u.Credentials,
		DeclaredDestinations: u.Destinations,
		Reason:               u.Reason,
	}
	for _, s := range u.Secrets {
		out.Secrets = append(out.Secrets, &reliantv1.SecretUseRef{
			EnvVar:        s.EnvVar,
			Project:       s.Project,
			Environment:   s.Environment,
			EnvironmentId: s.EnvironmentID,
			Name:          s.Name,
			Version:       s.Version,
			Protected:     s.Protected,
			OrgName:       s.OrgName,
		})
	}
	for _, f := range u.Files {
		out.Files = append(out.Files, &reliantv1.SecretUseFile{ArgvIndex: int32(f.ArgvIndex), Path: f.Path, Sha256: f.SHA256})
	}
	return out
}
>>>>>>> refs/remotes/origin/main

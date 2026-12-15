package core

import (
	"encoding/json"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ApprovalMetadataSecretUse is the approval metadata key of a secret-use
// card: an agent's run_with_secrets call, which asks the person to run one
// exact command on one machine with stored secrets in its environment.
const ApprovalMetadataSecretUse = "secret_use"

// ApprovalMetadataSecretExecCLI is the approval metadata key of a secret-use
// card `reliant secret exec` raised (internal/handlers/secret_exec): the
// machine it was raised from, its thread and its deadline (expires_at, RFC
// 3339). No run waits on such a card; the CLI polls it.
const ApprovalMetadataSecretExecCLI = "secret_exec_cli"

// SecretUse is what a secret-use card shows and binds. It names secrets,
// never their values; nothing in it is secret.
type SecretUse struct {
	Secrets    []SecretUseRef `json:"secrets"`
	Argv       []string       `json:"argv"`
	WorkingDir string         `json:"working_dir"`
	// MachineName and DaemonID are the run's own machine, where the command
	// runs and the only one its ticket can be redeemed for.
	MachineName string `json:"machine_name,omitempty"`
	DaemonID    string `json:"daemon_id"`
	// ArgvSHA256 and ScriptSHA256 are the digests the run is bound to
	// (secretexec.ArgvDigest, secretexec.FilesDigest over Files).
	ArgvSHA256   string          `json:"argv_sha256"`
	ScriptSHA256 string          `json:"script_sha256,omitempty"`
	Files        []SecretUseFile `json:"files,omitempty"`
	// Head, Dirty, Diff and DiffTruncated describe the checkout of the first
	// file inside one.
	Head          string `json:"head,omitempty"`
	Dirty         bool   `json:"dirty,omitempty"`
	Diff          string `json:"diff,omitempty"`
	DiffTruncated bool   `json:"diff_truncated,omitempty"`
	// Credentials is "none" or "inherit".
	Credentials string `json:"credentials"`
	// Destinations are declared by the agent, not enforced.
	Destinations []string `json:"destinations,omitempty"`
	Reason       string   `json:"reason"`
}

// SecretUseRef is one secret a SecretUse injects.
type SecretUseRef struct {
	EnvVar        string `json:"env_var"`
	OrgName       string `json:"org_name,omitempty"`
	Project       string `json:"project,omitempty"`
	Environment   string `json:"environment,omitempty"`
	EnvironmentID string `json:"environment_id"`
	Name          string `json:"name"`
	Version       uint32 `json:"version,omitempty"`
	Protected     bool   `json:"protected,omitempty"`
}

// Label is the secret as a person names it: <project>/<env>/<NAME>, or the
// environment id when it has no project and name.
func (r SecretUseRef) Label() string {
	return r.Where() + "/" + r.Name
}

// Where is the secret's environment: <project>/<env>, else its id.
func (r SecretUseRef) Where() string {
	if r.Project != "" && r.Environment != "" {
		return r.Project + "/" + r.Environment
	}
	return r.EnvironmentID
}

// SecretUseFile is one argv element that names a regular file.
type SecretUseFile struct {
	ArgvIndex int    `json:"argv_index"`
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
}

// SecretUse is the secret use a's card asks for, or nil when a is not a
// secret-use card.
func (a *Approval) SecretUse() *SecretUse {
	var meta struct {
		SecretUse *SecretUse `json:"secret_use"`
	}
	if a == nil || a.Metadata == nil || json.Unmarshal([]byte(*a.Metadata), &meta) != nil {
		return nil
	}
	if meta.SecretUse == nil || len(meta.SecretUse.Argv) == 0 {
		return nil
	}
	return meta.SecretUse
}

// Proto is the typed card of u, as ApprovalService and SecretExecService
// return it. Names only: the card never holds a value.
func (u *SecretUse) Proto() *reliantv1.SecretUse {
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

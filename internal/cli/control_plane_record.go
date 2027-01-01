package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/cloud"
)

// The control plane an env last rendered to, recorded so a command that only
// needs the endpoint can still reach it when the env's KCL does not compile.
//
// WHY A RECORD AND NOT A PARTIAL RENDER. A KCL compile error anywhere in the
// program fails the whole evaluation, so there is no way to read just the
// env's forge.ControlPlane out of a tree where an unrelated frontend's
// declaration is broken (waiting on a sibling-module pin bump, say). The
// commands that need only the endpoint (`forge domain show`, a rollback
// `forge domain bind`) are exactly the ones an operator reaches for while the
// tree is broken, so they fall back to the endpoint the env last rendered to,
// say so, and name the render failure.
//
// The record is written by every successful controlPlaneDeclaration and read
// beside the obs-target stamp (obs_target.go), which carries the same two
// fields; whichever is newer wins. It is machine-local state under .forge/,
// never a declaration: a clean checkout has none, and then the render error
// stands.

// controlPlaneRecordVersion moves when the record's shape does.
const controlPlaneRecordVersion = 1

type controlPlaneRecordFile struct {
	Version  int       `json:"version"`
	At       time.Time `json:"at"`
	Env      string    `json:"env"`
	Endpoint string    `json:"endpoint"`
	TokenEnv string    `json:"token_env,omitempty"`
}

func controlPlaneRecordPath(projectDir, env string) string {
	return filepath.Join(projectDir, ".forge", "state", "control-plane-"+env+".json")
}

// recordControlPlane stores env's rendered declaration. Best-effort: a record
// that cannot be written costs only the fallback, and must never fail the
// command that rendered.
func recordControlPlane(projectDir, env string, decl *cloud.Declaration) {
	if decl == nil || strings.TrimSpace(decl.Endpoint) == "" || !obsTargetCacheable(env) {
		return
	}
	data, err := json.Marshal(controlPlaneRecordFile{
		Version: controlPlaneRecordVersion, At: time.Now().UTC(), Env: env,
		Endpoint: decl.Endpoint, TokenEnv: decl.TokenEnv,
	})
	if err != nil {
		return
	}
	path := controlPlaneRecordPath(projectDir, env)
	if os.MkdirAll(filepath.Dir(path), 0o755) != nil {
		return
	}
	_ = atomicfile.WriteFile(path, data, 0o644)
}

// recordedControlPlane is the control plane env last rendered to, and when it
// was recorded; ok=false when this checkout has never recorded one. It reads
// this file's record and the obs-target stamp, ignoring the stamp's
// fingerprint and age: both describe a declaration that is no longer the
// current one, which is the point of a fallback.
func recordedControlPlane(projectDir, env string) (decl *cloud.Declaration, at time.Time, ok bool) {
	if !obsTargetCacheable(env) {
		return nil, time.Time{}, false
	}
	if data, err := os.ReadFile(controlPlaneRecordPath(projectDir, env)); err == nil {
		var f controlPlaneRecordFile
		if json.Unmarshal(data, &f) == nil && f.Version == controlPlaneRecordVersion && f.Env == env && strings.TrimSpace(f.Endpoint) != "" {
			decl, at, ok = &cloud.Declaration{Endpoint: f.Endpoint, TokenEnv: f.TokenEnv}, f.At, true
		}
	}
	if data, err := os.ReadFile(obsTargetPath(projectDir, env)); err == nil {
		var f obsTargetFile
		if json.Unmarshal(data, &f) == nil && f.Env == env && strings.TrimSpace(f.ControlPlane) != "" && (!ok || f.At.After(at)) {
			decl, at, ok = &cloud.Declaration{Endpoint: f.ControlPlane, TokenEnv: f.TokenEnv}, f.At, true
		}
	}
	return decl, at, ok
}

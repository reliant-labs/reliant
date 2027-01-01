package adminaction

import (
	"io/fs"

	"github.com/reliant-labs/forge/pkg/adminaction/manifest"
)

// The manifest half of the contract lives in pkg/adminaction/manifest, a
// leaf package a reader of the manifest alone (pkg/release) imports without
// this package's auth and telemetry graph. Every name is re-exported here
// unchanged.

// ManifestSchema, ManifestDir: see manifest.ManifestSchema, manifest.ManifestDir.
const (
	ManifestSchema = manifest.ManifestSchema
	ManifestDir    = manifest.ManifestDir
)

// MaxBulkRows is manifest.MaxBulkRows.
const MaxBulkRows = manifest.MaxBulkRows

// The Action.Confirm values (manifest.ConfirmClick, manifest.ConfirmTyped).
const (
	ConfirmClick = manifest.ConfirmClick
	ConfirmTyped = manifest.ConfirmTyped
)

// The Action.Reason values (manifest.ReasonRequired, manifest.ReasonOptional).
const (
	ReasonRequired = manifest.ReasonRequired
	ReasonOptional = manifest.ReasonOptional
)

// RedactKeyword is manifest.RedactKeyword.
const RedactKeyword = manifest.RedactKeyword

// RowSubjectKeyword is manifest.RowSubjectKeyword.
const RowSubjectKeyword = manifest.RowSubjectKeyword

// Manifest is manifest.Manifest: a project's (or one service's) actions.
type Manifest = manifest.Manifest

// Action is manifest.Action: one rpc an operator may run.
type Action = manifest.Action

// Field is manifest.Field: one request field's form options.
type Field = manifest.Field

// ManifestFileName is manifest.FileName.
func ManifestFileName(service string) string { return manifest.FileName(service) }

// SchemaDigest is manifest.SchemaDigest.
func SchemaDigest(request, response []byte) string { return manifest.SchemaDigest(request, response) }

// Encode is manifest.Encode.
func Encode(m Manifest) ([]byte, error) { return manifest.Encode(m) }

// Digest is manifest.Digest.
func Digest(m Manifest) (string, error) { return manifest.Digest(m) }

// Decode is manifest.Decode.
func Decode(raw []byte) (Manifest, error) { return manifest.Decode(raw) }

// ReadManifest is manifest.ReadManifest.
func ReadManifest(fsys fs.FS) (Manifest, bool, error) { return manifest.ReadManifest(fsys) }

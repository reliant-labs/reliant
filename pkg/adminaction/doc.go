// Package adminaction is the contract of a forge app's admin actions: the
// rpcs that declare (forge.v1.method).admin, which an operator runs against
// a deployed env from the Forge console, the CLI or a workflow.
//
// `forge generate` writes the project's actions under ManifestDir, one
// Manifest per proto service; ReadManifest reads them back as the one
// document the release shape and the control plane read to know what the
// running code offers. Decode validates one file.
package adminaction

// Copyright (c) 2026 Reliant Labs

//go:build !unix

package pnpmstore

import "io/fs"

// Umask has no meaning here: files take their mode from ACLs.
func Umask() fs.FileMode { return 0o022 }

// owned is false: Windows has no mode bits for Normalize to reset.
func owned(fs.FileInfo) bool { return false }

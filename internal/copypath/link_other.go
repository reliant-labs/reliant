// Copyright (c) 2026 Reliant Labs

//go:build !unix

package copypath

import "io/fs"

// sharedInode has no link count to read here: every file is copied.
func sharedInode(fs.FileInfo) bool { return false }

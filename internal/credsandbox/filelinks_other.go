// Copyright (c) 2026 Reliant Labs

//go:build !unix

package credsandbox

import "os"

// Refuse mutation when the platform cannot prove the file has a private inode.
func hasOtherLinks(info os.FileInfo) bool { return true }

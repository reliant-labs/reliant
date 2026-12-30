// Copyright (c) 2026 Reliant Labs
//go:build !linux

package proctree

import "os"

// writtenBytes is not known here: these kernels count operations, not bytes.
func writtenBytes(*os.ProcessState) *int64 { return nil }

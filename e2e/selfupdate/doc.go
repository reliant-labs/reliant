// Copyright (c) 2026 Reliant Labs

// Package selfupdate runs a real `reliant daemon start --auto-update`, has it
// install a second build of the same code over itself, and checks what
// survived: the pid, the commands it was running, their output and exit codes.
//
//	go test ./e2e/selfupdate/ -v
//
// The daemon is built with the selfupdate_e2e tag, the only build that can be
// pointed at a test's release server (internal/cliupdate/selfupdate_e2e.go,
// internal/toolexec/daemonruntime/selfupdate_e2e.go). Everything else is what
// ships: forge's stage, verify, probe, swap, exec, confirm and revert, the
// drain, and the gRPC stream to the gateway, which here is a stub on a
// loopback port. dev-docs/self-update.md describes what is tested.
//
// The tests are Linux only: they find what a daemon left running through
// /proc.
package selfupdate

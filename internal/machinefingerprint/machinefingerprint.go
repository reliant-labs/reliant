// Copyright (c) 2025 Reliant Labs

// Package machinefingerprint derives the fingerprint a self-hosted daemon
// reports in DaemonRegister.machine_fingerprint.
//
// # Why this exists
//
// A daemon's authoritative identity is the server-assigned daemon id it saves
// in its instance's data directory and re-asserts on every registration. A
// daemon that has no saved id — started from another directory, so another
// instance (daemoninstance), or one whose file was lost — registers as new,
// and the gateway's only way back to the existing machine was an exact
// hostname match. macOS reports `Seans-MacBook-Pro-2.local` or
// `seans-mbp-2.lan` depending on the network, so on 2026-12-10 a laptop came
// back as a second machine and every chat pinned to the first stayed on a
// machine that never reconnected. The fingerprint is a key that survives both:
// it is read from the OS, not from a file the daemon keeps, and it does not
// change with the network.
//
// # What goes in
//
//   - The OS machine id: IOPlatformUUID on macOS, /etc/machine-id (else
//     /var/lib/dbus/machine-id) on Linux, the MachineGuid registry value on
//     Windows. Stable across reboots, renames and network changes.
//   - The OS user id the daemon runs as (the uid; on Windows the SID). Two
//     people sharing one computer, each running a daemon under their own OS
//     account, have two home directories, two sets of checkouts and two
//     credentials: they are two machines to Reliant, and folding them into
//     one by a machine-wide key would let one adopt the other's machine row
//     if both ever signed in to the same Reliant account. The uid rather than
//     the username, because a username can be renamed.
//
// # What goes out
//
// HMAC-SHA256 of the two, keyed by a fixed Reliant-specific key, as lowercase
// hex. The raw machine id never leaves the machine: it is one-way hashed, and
// the key makes the result unlinkable to the same machine id hashed by any
// other software. It is an identity hint, never an authorization: the
// gateway only uses it to choose among the owner's own machines.
//
// # When it is empty
//
// Compute returns "" when there is no machine id to read, and inside a
// container. A container's /etc/machine-id is commonly baked into its image,
// so every container from one image would report the same fingerprint while
// being different machines; such a daemon keeps the hostname fallback.
//
//forge:exclude-contract: leaf helper over the OS (machine id, current user); no collaborator to fake
package machinefingerprint

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/user"
	"strconv"
	"strings"
	"sync"
)

// hmacKey keys the hash. Changing it changes every machine's fingerprint, so
// every machine would be unmatched once; the "v1" names the derivation for a
// future one to sit beside.
const hmacKey = "reliant/daemon-machine-fingerprint/v1"

// containerMarkers are files whose existence says this process runs in a
// container: Docker's, Podman's, and a Kubernetes service account mount.
var containerMarkers = []string{
	"/.dockerenv",
	"/run/.containerenv",
	"/var/run/secrets/kubernetes.io/serviceaccount",
}

var (
	once   sync.Once
	cached string
)

// Compute returns this machine's fingerprint for the OS user this process
// runs as, or "" when there is none to report (see the package doc). It is
// computed once per process: the inputs do not change while it runs.
func Compute() string {
	once.Do(func() {
		if inContainer(fileExists) {
			return
		}
		cached = derive(readRawMachineID(), currentUserKey())
	})
	return cached
}

// derive is the fingerprint of rawMachineID for userKey, or "" when either is
// unknown: a fingerprint without the user would merge two OS users' machines,
// and one without the machine id identifies nothing.
func derive(rawMachineID, userKey string) string {
	rawMachineID = strings.ToLower(strings.TrimSpace(rawMachineID))
	userKey = strings.TrimSpace(userKey)
	if rawMachineID == "" || userKey == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(hmacKey))
	// The NUL separator keeps ("ab","c") and ("a","bc") apart.
	mac.Write([]byte(rawMachineID))
	mac.Write([]byte{0})
	mac.Write([]byte(userKey))
	return hex.EncodeToString(mac.Sum(nil))
}

// currentUserKey is the OS user id this process runs as: user.Current's Uid
// (the SID on Windows), else the numeric uid where the OS has one.
func currentUserKey() string {
	if u, err := user.Current(); err == nil && strings.TrimSpace(u.Uid) != "" {
		return u.Uid
	}
	if uid := os.Getuid(); uid >= 0 {
		return strconv.Itoa(uid)
	}
	return ""
}

func inContainer(exists func(string) bool) bool {
	for _, marker := range containerMarkers {
		if exists(marker) {
			return true
		}
	}
	return false
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

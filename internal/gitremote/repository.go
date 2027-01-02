package gitremote

import "strings"

// DifferentRepository reports whether a and b are, for certain, remotes of two
// different repositories: both name a repository on a server (Canonical), and
// the two differ, ignoring case. Whatever cannot be told is false: no remote,
// a local path, and one path on two hosts when either remote is SSH, because
// an SSH host may be a name from that machine's ssh config
// (git@github-work:acme/shop is github.com/acme/shop there).
func DifferentRepository(a, b string) bool {
	hostA, pathA, sshA, okA := repositoryOf(a)
	hostB, pathB, sshB, okB := repositoryOf(b)
	switch {
	case !okA || !okB:
		return false
	case !samePath(pathA, pathB):
		return true
	}
	return !strings.EqualFold(hostA, hostB) && !sshA && !sshB
}

// samePath compares two repository paths, ignoring case. Bitbucket Server puts
// scm/ before the path over HTTP and not over SSH.
func samePath(a, b string) bool {
	return strings.EqualFold(a, b) || strings.EqualFold(a, "scm/"+b) || strings.EqualFold("scm/"+a, b)
}

// repositoryOf splits a remote into the host and repository path it names; ok
// is false for one that names no server.
func repositoryOf(remote string) (host, path string, ssh, ok bool) {
	u := strings.TrimSpace(remote)
	if len(u) > 1 && u[1] == ':' {
		return "", "", false, false // a Windows drive, C:/src/shop
	}
	bare := false
	if scheme, _, found := strings.Cut(u, "://"); found {
		if strings.EqualFold(scheme, "file") {
			return "", "", false, false
		}
		ssh = strings.Contains(strings.ToLower(scheme), "ssh")
	} else if colon := strings.IndexByte(u, ':'); colon > 0 && !strings.ContainsAny(u[:colon], `/\`) {
		// scp-like [user@]host:path, by git's rule: a colon before the
		// first slash. Spelled host/path here because Canonical reads the
		// form with no user as a host and a port.
		ssh = true
		h := u[:colon]
		if strings.Contains(h, "[") {
			return "", "", false, false // an IPv6 address has colons of its own
		}
		u = h[strings.LastIndexByte(h, '@')+1:] + "/" + strings.TrimPrefix(u[colon+1:], "/")
	} else {
		bare = true
	}
	host, path, ok = strings.Cut(Canonical(u), "/")
	path = strings.TrimPrefix(path, "~/") // the SSH account's home, as host:path means
	// Azure DevOps spells one repository's path differently per transport.
	switch strings.ToLower(host) {
	case "ssh.dev.azure.com":
		path = strings.TrimPrefix(path, "v3/")
	case "dev.azure.com":
		path = strings.Replace(path, "/_git/", "/", 1)
	}
	// With no scheme and no colon it is a local path to git, unless it is
	// the host/owner/repo spelling Canonical produces.
	if bare && !strings.Contains(host, ".") {
		ok = false
	}
	return host, path, ssh, ok
}

package gitremote

import "testing"

func TestDifferentRepository(t *testing.T) {
	t.Parallel()
	const https = "https://github.com/acme/shop.git"
	cases := []struct {
		name, a, b string
		want       bool
	}{
		{"ssh and https forms", https, "git@github.com:acme/shop.git", false},
		{"ssh url and https", https, "ssh://git@github.com:22/acme/shop", false},
		{"case", https, "https://GitHub.com/Acme/Shop", false},
		{"scp with no user", https, "github.com:acme/shop.git", false},
		{"ssh config alias", https, "git@github-work:acme/shop.git", false},
		{"ssh over port 443", https, "ssh://git@ssh.github.com:443/acme/shop.git", false},
		{"azure devops transports", "https://dev.azure.com/org/proj/_git/shop", "git@ssh.dev.azure.com:v3/org/proj/shop", false},
		{"bitbucket server transports", "https://git.example.com/scm/proj/shop.git", "ssh://git@git.example.com:7999/proj/shop.git", false},
		{"home relative", "ssh://git@example.com/~/shop.git", "git@example.com:shop.git", false},
		{"an ipv6 scp host", "ssh://git@[2001:db8::1]/acme/shop", "git@[2001:db8::1]:acme/shop", false},
		{"nothing on one side", https, "", false},
		{"nothing on either", "", "", false},
		{"a local path", https, "/srv/git/other.git", false},
		{"a file url", https, "file://localhost/srv/git/other.git", false},
		{"a relative path", https, "../other", false},
		{"a relative path with no dot", https, "repos/other", false},
		{"the canonical spelling", https, "github.com/acme/shop", false},
		{"the canonical spelling of another", https, "github.com/acme/other", true},
		{"a windows path", https, `C:\src\widgets`, false},
		{"a windows path with slashes", https, "C:/src/widgets", false},
		{"another name", https, "https://github.com/acme/other.git", true},
		{"another owner", https, "git@github.com:someone/shop.git", true},
		{"another repository behind an alias", https, "git@github-work:acme/other.git", true},
		{"another host over https", https, "https://gitlab.com/acme/shop", true},
		{"another repository with no user", https, "github.com:acme/other", true},
	}
	for _, tc := range cases {
		if got := DifferentRepository(tc.a, tc.b); got != tc.want {
			t.Errorf("%s: DifferentRepository(%q, %q) = %v, want %v", tc.name, tc.a, tc.b, got, tc.want)
		}
		if got := DifferentRepository(tc.b, tc.a); got != tc.want {
			t.Errorf("%s: DifferentRepository(%q, %q) = %v, want %v (symmetry)", tc.name, tc.b, tc.a, got, tc.want)
		}
	}
}

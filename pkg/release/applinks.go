package release

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// associatedDomainRE is a bare, lowercase DNS hostname with at least two
// labels and an alphabetic top-level label. It deliberately refuses a scheme,
// port, path, wildcard and an IP literal: a wildcard cannot serve
// `webcredentials`, and an association file is fetched from the exact host.
var associatedDomainRE = regexp.MustCompile(`^([a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

// ValidateAssociatedDomain checks the host an association file
// (apple-app-site-association, assetlinks.json) is served from.
func ValidateAssociatedDomain(domain string) error {
	if len(domain) > 253 || !associatedDomainRE.MatchString(domain) {
		return fmt.Errorf("associated domain %q must be a bare lowercase hostname such as links.acme.example: no scheme, port, path, wildcard or IP address", domain)
	}
	return nil
}

// ParseUniversalLink splits a mobile app's universal link (an exact https URL,
// ShapeIdentityClientApp.NativeRedirects) into the host its association files
// are served from and the one path it claims. The host must be one an
// association file can be fetched from ([ValidateAssociatedDomain]): the
// platforms fetch https://<host>/.well-known/... on the default port, so a link
// with a port cannot be bound to an app.
func ParseUniversalLink(link string) (host, path string, err error) {
	u, perr := url.Parse(link)
	if perr != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(link, "*#?") {
		return "", "", fmt.Errorf("universal link %q must be an exact https URL (no query, fragment, wildcard or user info)", link)
	}
	if u.Port() != "" {
		return "", "", fmt.Errorf("universal link %q has a port: an association file is fetched from the host's default https port, so it cannot be bound to this link", link)
	}
	host = u.Hostname()
	if err := ValidateAssociatedDomain(host); err != nil {
		return "", "", fmt.Errorf("universal link %q: %w", link, err)
	}
	if u.Path == "" || u.Path == "/" {
		return "", "", fmt.Errorf("universal link %q names no path: an app claims one callback path, not its whole host", link)
	}
	return host, u.EscapedPath(), nil
}

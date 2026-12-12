package v1alpha1

import (
	"fmt"
	"testing"
)

// SMTPServers is what a hosted platform opens SMTP egress for, so the
// Restricted profile admits the submission ports only and never 25. The
// structural rules (a host, a port in range, no duplicate, a bounded list)
// hold under every profile.
func TestSMTPServers(t *testing.T) {
	spec := func(servers ...SMTPServer) WorkloadSpec {
		return WorkloadSpec{Kind: KindService, Image: pinnedImage, SMTPServers: servers}
	}
	postmark := SMTPServer{Host: "smtp.postmarkapp.com", Port: 587}
	ses := SMTPServer{Host: "email-smtp.us-east-2.amazonaws.com", Port: 465}
	mustPass(t, spec(postmark, ses), ProfileRestricted)
	mustPass(t, spec(SMTPServer{Host: "203.0.113.25", Port: 587}, SMTPServer{Host: "[2001:db8::25]", Port: 465}), ProfileRestricted)
	// A cluster you run may name any port: forge renders nothing from it.
	mustPass(t, spec(SMTPServer{Host: "mx.acme.com", Port: 25}), ProfileFull)

	for name, c := range map[string]struct {
		s    WorkloadSpec
		p    Profile
		want string
	}{
		"port 25 hosted":   {spec(SMTPServer{Host: "mx.acme.com", Port: 25}), ProfileRestricted, "smtpServers mx.acme.com: port 25 is not allowed under the restricted profile"},
		"port 2525 hosted": {spec(SMTPServer{Host: "smtp.acme.com", Port: 2525}), ProfileRestricted, "on 587 (STARTTLS) or 465 (implicit TLS), never 25"},
		"a URL":            {spec(SMTPServer{Host: "smtp://smtp.acme.com", Port: 587}), ProfileFull, `smtpServers host "smtp://smtp.acme.com" must be a host name or an IP address`},
		"host and port":    {spec(SMTPServer{Host: "smtp.acme.com:587", Port: 587}), ProfileFull, "must be a host name or an IP address"},
		"no host":          {spec(SMTPServer{Port: 587}), ProfileFull, `smtpServers host ""`},
		"port 0":           {spec(SMTPServer{Host: "smtp.acme.com"}), ProfileFull, "port 0 must be 1-65535"},
		"twice":            {spec(postmark, postmark), ProfileFull, "smtpServers lists smtp.postmarkapp.com:587 twice"},
		"too many": {spec(func() []SMTPServer {
			var out []SMTPServer
			for i := range MaxSMTPServers + 1 {
				out = append(out, SMTPServer{Host: fmt.Sprintf("smtp%d.acme.com", i), Port: 587})
			}
			return out
		}()...), ProfileFull, "at most 8"},
	} {
		t.Run(name, func(t *testing.T) {
			mustFail(t, c.s.Validate(c.p), c.want)
		})
	}
}

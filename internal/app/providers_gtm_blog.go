package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/errreason"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// gtmBlogHost is the hosted blog's publisher: control-plane's
// StaticSiteInternalService, signed as the internal service. nil (the blog
// unavailable) on a deployment that is not hosted or has no internal-service
// secret: only the platform hosts blogs.
func gtmBlogHost(cfg *configv1.ControlPlaneConfig) gtmsvc.BlogHost {
	cp := ControlPlaneEndpoint(cfg)
	if !cp.Hosted() || cp.InternalServiceSecret == "" {
		return nil
	}
	secret := cp.InternalServiceSecret
	return controlPlaneBlogHost{cp: controlplane.NewInstrumented(controlplane.Deps{
		ControlPlane: cfg,
		Sign:         func() (string, error) { return auth.SignInternalServiceToken(secret) },
	})}
}

// controlPlaneBlogHost is gtm.BlogHost over the control-plane client.
type controlPlaneBlogHost struct{ cp controlplane.Service }

func (h controlPlaneBlogHost) Publish(ctx context.Context, orgID string, siteTarGz []byte) (gtmsvc.BlogSite, bool, error) {
	site, unchanged, err := h.cp.PublishOrgSite(ctx, orgID, controlplane.OrgSiteGTMBlog, siteTarGz)
	if err != nil {
		return gtmsvc.BlogSite{}, false, blogHostErr(err)
	}
	return blogSiteOf(site), unchanged, nil
}

func (h controlPlaneBlogHost) Site(ctx context.Context, orgID string) (gtmsvc.BlogSite, error) {
	site, err := h.cp.GetOrgSite(ctx, orgID, controlplane.OrgSiteGTMBlog)
	if err != nil {
		return gtmsvc.BlogSite{}, blogHostErr(err)
	}
	return blogSiteOf(site), nil
}

func blogSiteOf(s controlplane.OrgSite) gtmsvc.BlogSite {
	out := gtmsvc.BlogSite{
		Project: s.Project, Environment: s.Environment, EnvironmentID: s.EnvironmentID,
		ReleaseDigest: s.ReleaseDigest, Hostname: strings.ToLower(s.Hostname),
	}
	for _, u := range s.CustomDomainURLs {
		if d := strings.ToLower(strings.TrimPrefix(u, "https://")); d != "" && !strings.ContainsAny(d, "/:") {
			out.CustomDomain = d
			break
		}
	}
	return out
}

// blogHostErr maps the control plane's answers onto the domain's: the org's
// hosting holding the site, its owner without an email, the platform unable to
// host it, a site never published. Anything else is an outage, kept as the cause.
func blogHostErr(err error) error {
	if errors.Is(err, controlplane.ErrOrgSiteUnsupported) {
		return gtmsvc.ErrBlogUnavailable
	}
	var cpErr *controlplane.ProjectOrgMoveError
	if errors.As(err, &cpErr) {
		switch cpErr.Code {
		case "failed_precondition":
			if cpErr.Reason == errreason.AccountRequired {
				return gtmsvc.ErrBlogNeedsEmail
			}
			return fmt.Errorf("%w (%s)", gtmsvc.ErrBlogHeld, cpErr.Message)
		case "not_found":
			return gtmsvc.ErrNotFound
		case "unimplemented", "permission_denied", "unauthenticated":
			return gtmsvc.ErrBlogUnavailable
		}
	}
	return err
}

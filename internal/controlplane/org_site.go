package controlplane

import (
	"context"
	"errors"
)

// StaticSiteInternalService (control-plane), withheld from the exported
// contract like OrgNotifyInternalService: Connect unary over plain HTTP+JSON,
// signed with this process's internal-service identity.
const (
	publishOrgSitePath = "/controlplane.v1.StaticSiteInternalService/PublishOrgSite"
	getOrgSitePath     = "/controlplane.v1.StaticSiteInternalService/GetOrgSite"
)

// OrgSiteGTMBlog is the org's hosted GTM blog, the one platform-owned site
// kind (OrgSiteKind ORG_SITE_KIND_GTM_BLOG).
const OrgSiteGTMBlog = "ORG_SITE_KIND_GTM_BLOG"

// ErrOrgSiteUnsupported is a control plane without StaticSiteInternalService
// (or one that hosts no static sites), or an adapter with no
// internal-service identity to call it with.
var ErrOrgSiteUnsupported = errors.New("controlplane: hosting an organization's site is not available")

// OrgSite is where an org's platform-owned site lives
// (StaticSiteInternalService's OrgSiteInfo).
type OrgSite struct {
	Project       string `json:"project"`
	Environment   string `json:"environment"`
	EnvironmentID string `json:"environmentId"`
	DeploymentID  string `json:"deploymentId"`
	// ReleaseDigest is the live release; "" before the first is served.
	ReleaseDigest string `json:"releaseDigest"`
	// Hostname and URL are the platform hostname; "" until it is minted,
	// which follows the first publish within seconds.
	Hostname string `json:"hostname"`
	URL      string `json:"url"`
	// CustomDomainURLs are the live custom domains bound to the site.
	CustomDomainURLs []string `json:"customDomainUrls"`
}

// PublishOrgSite is Service.PublishOrgSite.
func (c *client) PublishOrgSite(ctx context.Context, orgID, site string, siteTarGz []byte) (OrgSite, bool, error) {
	// A bytes field is base64 in Connect's JSON; encoding/json writes a
	// []byte as exactly that.
	in := map[string]any{"orgId": orgID, "site": site, "siteTarGz": siteTarGz}
	var out struct {
		Site      OrgSite `json:"site"`
		Unchanged bool    `json:"unchanged"`
	}
	if err := c.orgSiteCall(ctx, publishOrgSitePath, in, &out); err != nil {
		return OrgSite{}, false, err
	}
	return out.Site, out.Unchanged, nil
}

// GetOrgSite is Service.GetOrgSite.
func (c *client) GetOrgSite(ctx context.Context, orgID, site string) (OrgSite, error) {
	var out struct {
		Site OrgSite `json:"site"`
	}
	if err := c.orgSiteCall(ctx, getOrgSitePath, map[string]any{"orgId": orgID, "site": site}, &out); err != nil {
		return OrgSite{}, err
	}
	return out.Site, nil
}

func (c *client) orgSiteCall(ctx context.Context, path string, in, out any) error {
	err := c.internalCall(ctx, path, in, out, 1<<20)
	if errors.Is(err, ErrProjectOrgMoveUnsupported) {
		return ErrOrgSiteUnsupported
	}
	return err
}

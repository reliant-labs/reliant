package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/internal/sbom"
	"github.com/reliant-labs/forge/internal/securityreport"
	"github.com/reliant-labs/forge/pkg/release"
)

// planHostedSiteSBOM plans a hosted static site's SBOM. Its bundle carries no
// package metadata, so the SBOM is of the frontend's lockfile (amendment 5),
// in the checkout the site was built from: this one, or a git-sourced
// frontend's source at the pinned commit. A folder published as it is has no
// build a lockfile would describe, so without one its published files are
// read, where the env's control plane records such an SBOM
// (sbomCut.PublishedSites). refusal is the ref of a site no SBOM can be made
// for, nil otherwise.
func planHostedSiteSBOM(ctx context.Context, in sbomCut, name string, site hostedSite, art release.Artifact) (plan plannedSBOM, refusal *release.SBOMRef) {
	unavailable := func(source, reason string) (plannedSBOM, *release.SBOMRef) {
		return plannedSBOM{}, &release.SBOMRef{Status: release.SBOMStatusUnavailable, Source: source, Reason: reason}
	}
	if site.unresolved != "" {
		return unavailable(release.SBOMSourceLockfile, site.unresolved)
	}
	if site.dir == "" {
		return unavailable(release.SBOMSourceLockfile, fmt.Sprintf("frontend %s has no directory in this checkout to read a lockfile from", site.name))
	}
	if lock := findLockfile(site.dir, site.root, jsLockfiles); lock != "" {
		return plannedSBOM{name: name, target: sbom.Target{Name: name, Kind: sbom.KindLockfile, Ref: lock}}, nil
	}
	if site.publishedAsIs() && in.PublishedSites != nil {
		records, err := in.PublishedSites(ctx)
		if err != nil {
			return noLockfile(in, site, fmt.Sprintf("; its published files were not read: %v", err))
		}
		if !records {
			return noLockfile(in, site, "; it is a folder of files forge publishes without a build, so there is no package list to read, "+
				"and the env's control plane does not record an SBOM of such a site for this organization")
		}
		plan, why := planPublishedSiteSBOM(ctx, in, name, site, art)
		if why != "" {
			return unavailable(release.SBOMSourcePublishedSite, why)
		}
		return plan, nil
	}
	return noLockfile(in, site, "")
}

// noLockfile refuses the SBOM of a site no lockfile describes; also is what
// else to say about it.
func noLockfile(in sbomCut, site hostedSite, also string) (plannedSBOM, *release.SBOMRef) {
	where := relOrAbs(in.ProjectDir, site.dir)
	if site.source != "" {
		where = fmt.Sprintf("its source %s (%s), up to that checkout's root", site.source, site.dir)
	}
	return plannedSBOM{}, &release.SBOMRef{Status: release.SBOMStatusUnavailable, Source: release.SBOMSourceLockfile,
		Reason: fmt.Sprintf("frontend %s has no lockfile (%s) in %s or above it%s", site.name, strings.Join(jsLockfiles, ", "), where, also)}
}

// publishedAsIs reports whether the site is a folder of files forge publishes
// without building: type "static" with no build_cmd, whose public_dir is the
// folder itself, and no package.json in it or above it (up to its root). Its
// packages, if it has any, are in the folder. Everything else is the output
// of a build (forge's, or one run before it: a public_dir or a bundle of
// built files), and only the lockfile it was built from can describe it.
func (s hostedSite) publishedAsIs() bool {
	return s.fe.Type == frontendTypeStatic && len(s.fe.BuildCmd) == 0 && len(s.fe.Bundle) == 0 &&
		s.fe.PublicDir != "" && filepath.Clean(s.fe.PublicDir) == "." &&
		findLockfile(s.dir, s.root, []string{"package.json"}) == ""
}

// planPublishedSiteSBOM plans the SBOM of a site published as it is
// (publishedAsIs) that has no lockfile: syft's directory scan of the PUBLISHED
// files, so a page with no packages gets an SBOM that lists none. It never
// scans the folder itself, which holds what is not published (secrets/,
// deploy/, hidden files): the tree is assembled again by the code that
// published it, and must have the digest the release records.
//
// JavaScript the scan cannot list is never passed over in silence: a package
// manifest with no lockfile refuses the SBOM, and scripts are named in its
// coverage note.
//
// The caller removes the plan's tempDir once syft has run. refusal is why no
// SBOM can be made.
func planPublishedSiteSBOM(ctx context.Context, in sbomCut, name string, site hostedSite, art release.Artifact) (plan plannedSBOM, refusal string) {
	published, ok := art.SharedDigest()
	if !ok {
		return plannedSBOM{}, fmt.Sprintf("frontend %s has no one digest to describe", site.name)
	}
	tmp, err := os.MkdirTemp("", "forge-site-sbom-")
	if err != nil {
		return plannedSBOM{}, fmt.Sprintf("frontend %s: %v", site.name, err)
	}
	defer func() {
		if refusal != "" {
			_ = os.RemoveAll(tmp)
		}
	}()
	fe := site.fe
	fe.Project = in.Entities.Project
	if fe.Path, err = filepath.Abs(site.dir); err != nil {
		return plannedSBOM{}, fmt.Sprintf("frontend %s: %v", site.name, err)
	}
	// The files name the release that published them (its marker), which for
	// a site carried unchanged is the earlier one.
	version := in.Version
	if art.CarriedFrom != "" {
		version = art.CarriedFrom
	}
	tree := filepath.Join(tmp, "site")
	digest, err := deploytarget.AssembleUnbuiltSite(ctx, in.ProjectDir, hostedSiteRelease(fe, in.Env, version), tree)
	if err != nil {
		return plannedSBOM{}, fmt.Sprintf("frontend %s: its published files could not be assembled to read: %v", site.name, err)
	}
	if digest != published {
		return plannedSBOM{}, fmt.Sprintf("frontend %s: the files in %s are not the ones this release published (%s, not %s); cut a release that builds it",
			site.name, relOrAbs(in.ProjectDir, site.dir), digest, published)
	}
	manifests, note, err := securityreport.UnlistedSiteCode(tree)
	if err != nil {
		return plannedSBOM{}, fmt.Sprintf("frontend %s: its published files could not be read: %v", site.name, err)
	}
	if len(manifests) > 0 {
		return plannedSBOM{}, fmt.Sprintf("frontend %s publishes %s with no lockfile (%s) beside or above to list the packages", site.name, strings.Join(manifests, ", "), strings.Join(jsLockfiles, ", "))
	}
	return plannedSBOM{
		name: name, tempDir: tmp, source: release.SBOMSourcePublishedSite, coverage: note,
		target: sbom.Target{Name: name, Kind: sbom.KindDir, Ref: tree, Subject: published},
	}, ""
}

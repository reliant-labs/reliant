// Copyright (c) 2025 Reliant Labs

// Package orgpermcontract holds the web console's org permission catalog
// (frontends/web/src/services/controlPlane/orgPermissionCatalog.json, read by
// Settings › Members › Permissions) to forge's scope catalog
// (pkg/accesstoken/catalog.go) at the forge this module pins:
//
//   - every org permission (forge's standard and sensitive classes, which
//     control-plane's orggrants.OrgScopes is derived from) is either offered
//     by the page or named as not offered, with a reason, and nothing else is;
//   - the Developer level is exactly the org-permission part of forge's
//     developer bundle (ExpandBundle), so a scope forge adds to or drops from
//     the bundle fails here at the pin bump that brings it;
//   - Viewer is read-only standard scopes inside Developer, no level holds a
//     sensitive scope, and every scope the page marks sensitive is one forge
//     classifies sensitive.
//
// It has no code of its own: the test is the contract.
package orgpermcontract

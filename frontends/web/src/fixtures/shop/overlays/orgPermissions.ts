// Copyright (c) 2026 Reliant Labs

/**
 * The `org-permissions` overlay: Settings › Members › Permissions in an org
 * shaped like a real one that outgrew the old people × environments grid —
 * 19 live environments across 16 apps, four of them called `dev`, two of
 * those local, and one environment recorded before environments carried
 * their app.
 *
 *   jon    owner, founder; missing three of the role's permissions (rows a
 *          backfill never wrote)
 *   alex   admin: the signed-in caller, who may grant what they hold
 *   maya   Viewer, plus two org-wide extras and eight single-environment
 *          grants picked up one at a time
 *   priya  Developer
 *   sam    no org-wide access
 *
 * Saves are answered with the set sent, so the page behaves as it does
 * against a control plane (the read-only demo refuses them first).
 */

import { DeployEnvironmentKind } from "@/gen/controlplane/controlplane/v1/deploy_pb";
import { AccessTokenService } from "@/gen/controlplane/services/access_token/v1/access_token_pb";
import { OrganizationService } from "@/gen/controlplane/services/organization/v1/organization_pb";

import { defineFixturePack, type FixturePack } from "../../transport";
import { serve } from "../handlers/serve";
import { DAY } from "../shopStory";
import { APP_USER, tsAgo } from "../workspace";

// The org permissions an admin holds by role (forge's standard and sensitive
// classes the page offers), and the developer level's.
const ADMIN = [
  "deploy:read", "deploy:write", "deploy:config:read", "secret:read", "secret:write", "secret:use",
  "domain:read", "domain:write", "obs:write", "obs:content:read", "events:read", "admin:read", "admin:invoke",
  "runbooks:review", "status:write", "status:publish", "vuln:read", "sbom:write", "tests:read",
  "changes:read", "changes:write", "changes:launch", "db:query", "storage:read", "identity:read",
  "identity:manage", "billing:read", "cluster:manage", "token:read", "token:write",
];
const VIEWER = ["deploy:read", "domain:read", "tests:read", "vuln:read", "changes:read", "events:read"];
const DEVELOPER = [
  "deploy:read", "deploy:write", "domain:read", "obs:write", "events:read", "admin:read", "runbooks:review",
  "status:write", "vuln:read", "sbom:write", "tests:read", "changes:read", "changes:write",
];
const ENV_SCOPES = [
  "deploy:write", "secret:write", "db:query", "storage:read", "deploy:config:read", "changes:write",
  "changes:launch", "changes:read", "obs:content:read", "events:read", "admin:read", "admin:invoke",
  "secret:use", "status:write", "status:publish",
];

const { PERSISTENT, PREVIEW, LOCAL, UNSPECIFIED } = DeployEnvironmentKind;
const ENVIRONMENTS: [id: string, project: string, name: string, kind: DeployEnvironmentKind, isProtected?: boolean][] = [
  ["env-admin-console-prod", "admin-console", "prod", PERSISTENT, true],
  ["env-analytics-prod", "analytics", "prod", PERSISTENT],
  ["env-auth-prod", "auth", "prod", PERSISTENT, true],
  ["env-billing-prod", "billing", "prod", PERSISTENT, true],
  ["env-checkout-dev", "checkout", "dev", LOCAL],
  ["env-checkout-prod", "checkout", "prod", PERSISTENT, true],
  ["env-docs-prod", "docs", "prod", PERSISTENT],
  ["env-inventory-prod", "inventory", "prod", PERSISTENT],
  ["env-landing-pr-42", "landing", "pr-42", PREVIEW],
  ["env-landing-prod", "landing", "prod", PERSISTENT],
  ["env-ledger-prod", "ledger", "prod", PERSISTENT, true],
  ["env-mailer-prod", "mailer", "prod", PERSISTENT],
  ["env-ml-train-dev", "ml-train", "dev", PERSISTENT],
  ["env-notifier-prod", "notifier", "prod", PERSISTENT],
  ["env-search-dev", "search", "dev", LOCAL],
  ["env-status-prod", "status", "prod", PERSISTENT],
  ["env-storefront-dev", "storefront", "dev", PERSISTENT],
  ["env-storefront-prod", "storefront", "prod", PERSISTENT, true],
  // Recorded before environments carried their app.
  ["env-legacy-prod", "", "prod", UNSPECIFIED],
];

const PEOPLE = {
  jon: { userId: "user-jon", email: "jon@example.com", name: "Jon", joinedAgo: 400 * DAY },
  maya: { userId: "user-maya", email: "maya@example.com", name: "Maya", joinedAgo: 1 * DAY },
  priya: { userId: "user-priya", email: "priya@example.com", name: "Priya", joinedAgo: 120 * DAY },
  sam: { userId: "user-sam", email: "sam@example.com", name: "Sam", joinedAgo: 3 * DAY },
};

function grantsList() {
  const bound = (environmentId: string, ...scopes: string[]) => ({ environmentId, scopes });
  return {
    members: [
      {
        userId: PEOPLE.jon.userId, email: PEOPLE.jon.email, role: "owner",
        scopes: ADMIN.filter((s) => !["admin:read", "admin:invoke", "events:read"].includes(s)), environmentGrants: [],
      },
      { userId: APP_USER.id, email: APP_USER.email, role: "admin", scopes: ADMIN, environmentGrants: [] },
      {
        userId: PEOPLE.maya.userId, email: PEOPLE.maya.email, role: "member",
        scopes: [...VIEWER, "db:query", "obs:write"],
        environmentGrants: [
          bound("env-storefront-prod", "changes:read", "deploy:write"),
          bound("env-landing-pr-42", "obs:content:read"),
          bound("env-status-prod", "events:read"),
          bound("env-ledger-prod", "storage:read"),
          bound("env-ml-train-dev", "deploy:write", "secret:write"),
          bound("env-legacy-prod", "deploy:config:read"),
          bound("env-checkout-dev", "secret:write"),
          bound("env-search-dev", "secret:write"),
        ],
      },
      { userId: PEOPLE.priya.userId, email: PEOPLE.priya.email, role: "member", scopes: DEVELOPER, environmentGrants: [] },
      { userId: PEOPLE.sam.userId, email: PEOPLE.sam.email, role: "member", scopes: [], environmentGrants: [] },
    ],
    grantable: ADMIN,
    environments: ENVIRONMENTS.map(([id, project, name, kind, isProtected = false]) => ({
      id, project, name, kind, protected: isProtected, grantable: ENV_SCOPES,
    })),
    environmentScopes: ENV_SCOPES,
  };
}

export function orgPermissionsOverlay(): FixturePack {
  return defineFixturePack({
    name: "org-permissions",
    scenario: {
      ...serve(AccessTokenService, {
        listOrgMemberGrants: grantsList,
        updateOrgMemberGrants: (req) => ({
          member: {
            userId: req.userId, email: "", role: "member", scopes: req.scopes,
            environmentGrants: req.environmentGrants?.environments ?? [],
          },
        }),
      }),
      ...serve(OrganizationService, {
        listMembers: () => {
          const member = (p: { userId: string; email: string; name: string; joinedAgo: number }, role: string, isFounder = false) => ({
            userId: p.userId, email: p.email, name: p.name, avatarUrl: "", role, joinedAt: tsAgo(p.joinedAgo), isFounder, externalId: p.userId,
          });
          const members = [
            member(PEOPLE.jon, "owner", true),
            member({ userId: APP_USER.id, email: APP_USER.email, name: APP_USER.name, joinedAgo: 20 * DAY }, "admin"),
            member(PEOPLE.maya, "member"),
            member(PEOPLE.priya, "member"),
            member(PEOPLE.sam, "member"),
          ];
          return { members, nextPageToken: "", seats: { members: members.length, pendingInvitations: 0, limit: 10 } };
        },
      }),
    },
  });
}

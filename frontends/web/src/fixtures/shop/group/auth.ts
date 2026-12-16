// Copyright (c) 2026 Reliant Labs

/**
 * The group world's auth story (fixtures/shop/groupWorld.ts): per-app
 * tweaks (multiApp.ts groupTweak, registered when this module loads) and
 * overlays for reads the multi-app scenario does not route (`overlays`).
 * Both worlds load it: one app (shop, all its services) and the split group.
 *
 * Every app runs the shop story's sign-in service, so without this the group
 * would show shop's issuer and shop's customers three times. Each other app
 * signs its own people in on its own issuer:
 *
 *   issuer   `accounts.billing.example.com` (prod), `billing-staging-7f3k…`;
 *            its application `billing-web`
 *   people   the shop sample's population, each renamed for the app (the
 *            same first names, another surname, so another person), with
 *            ListUsers and GetUser agreeing on them. Their ids carry the
 *            app's prefix, except GROUP_SHARED_USER_IDS (multiApp.ts): prod's
 *            first customer, `sub_d4701c16`, has that id in every app, three
 *            people under one id, as instances minting their own ids can
 *            produce. The
 *            group's list tells them apart by instance
 *            (EnvPage/IdentityUsers.tsx; Console/__tests__/groupReview.identity.test.tsx).
 *   billing  sends no email (its invitations and resets hand back a link)
 *            and declares one role of its own, `refunds`.
 *
 * A forge app declares at most one managed identity per environment
 * (forge.ManagedIdentity), so shop alone has one instance; the group has
 * three, behind the sign-in service switcher (EnvPage/IdentityTab.tsx).
 */

import { clone, create } from "@bufbuild/protobuf";

import { IdentityAppSchema, IdentityMailDelivery, IdentityRoleSchema, IdentityUserSchema, type IdentityUser } from "@/gen/controlplane/controlplane/v1/identity_pb";
import { IdentityService, type GetIdentityStatusResponse, type GetIdentityUserResponse, type ListIdentityUsersResponse } from "@/gen/controlplane/services/identity/v1/identity_pb";

import type { FixturePack } from "../../transport";
import { groupTweak, type GroupApp } from "../multiApp";

const SURNAMES = ["Okafor", "Lindqvist", "Moreau", "Tanaka", "Haddad", "Novak", "Ferreira", "Kowalski", "Brennan", "Iyer", "Castillo", "Weber", "Achebe", "Lund"];

const others = (app: GroupApp) => app.app !== "shop";
const billing = (app: GroupApp) => app.app === "billing";

/** A stable index for `text`. */
function hash(text: string): number {
  let h = 0;
  for (const c of text) h = (h * 31 + c.charCodeAt(0)) >>> 0;
  return h;
}

/**
 * shop's person as `app`'s own: the first name kept, another surname, an
 * email made from them. A copy: the sample's users are shared by every app's
 * answer (handlers/inventory.ts caches them).
 */
function rename(app: GroupApp, sample: IdentityUser): IdentityUser {
  const user = clone(IdentityUserSchema, sample);
  const first = user.displayName.split(" ")[0] || user.email.split("@")[0] || "user";
  const last = SURNAMES[hash(`${app.app}:${user.userId}`) % SURNAMES.length]!;
  user.displayName = `${first} ${last}`;
  user.email = `${first}.${last}`.toLowerCase().replace(/[^a-z.]/g, "") + "@example.com";
  return user;
}

groupTweak(
  IdentityService,
  "GetIdentityStatus",
  (app, answer) => {
    const status = answer as GetIdentityStatusResponse;
    status.issuer = status.issuer.replace("shop", app.app);
    if (status.domain) status.domain = status.domain.replace("shop", app.app);
    status.apps = status.apps.map((registered) => Object.assign(clone(IdentityAppSchema, registered), { name: registered.name.replace("shop", app.app) }));
    return answer;
  },
  others,
);

groupTweak(
  IdentityService,
  "ListUsers",
  (app, answer) => {
    const res = answer as ListIdentityUsersResponse;
    res.users = res.users.map((user) => rename(app, user));
    return answer;
  },
  others,
);

groupTweak(
  IdentityService,
  "GetIdentityStatus",
  (_app, answer) => {
    (answer as GetIdentityStatusResponse).mailDelivery = IdentityMailDelivery.NONE;
    return answer;
  },
  billing,
);

groupTweak(
  IdentityService,
  "ListUsers",
  (_app, answer) => {
    const res = answer as ListIdentityUsersResponse;
    if (!res.roles.some((role) => role.key === "refunds")) res.roles = [...res.roles, create(IdentityRoleSchema, { key: "refunds", displayName: "Refunds desk", declared: false })];
    return answer;
  },
  billing,
);

groupTweak(
  IdentityService,
  "GetUser",
  (app, answer) => {
    const res = answer as GetIdentityUserResponse;
    if (res.user) res.user = rename(app, res.user);
    return answer;
  },
  others,
);

export function overlays(_opts: { split: boolean }): FixturePack[] {
  return [];
}

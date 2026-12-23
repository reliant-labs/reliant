// Copyright (c) 2026 Reliant Labs
import { createClient } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";

import { AccessTokenService } from "@/gen/controlplane/services/access_token/v1/access_token_pb";
import { DeployEnvironmentKind } from "@/gen/controlplane/controlplane/v1/deploy_pb";

import { createFixtureTransport, defineFixturePack } from "../../transport";
import { shopAppPack } from "../app";
import { SHOP_READ_ONLY_MESSAGE } from "../index";
import { SHOP_OVERLAYS } from "../overlays";
import { demoNow } from "../shopStory";

describe("the org-permissions overlay (fixtures)", () => {
  it("answers an org of 19 environments across 16 apps, four called dev", async () => {
    const pack = defineFixturePack({ name: "test", extends: [shopAppPack({ now: demoNow() }), SHOP_OVERLAYS["org-permissions"]()] });
    const transport = createFixtureTransport({ pack, now: demoNow, readOnly: true, readOnlyMessage: SHOP_READ_ONLY_MESSAGE });
    const res = await createClient(AccessTokenService, transport).listOrgMemberGrants({});
    expect(res.environments).toHaveLength(19);
    expect(new Set(res.environments.map((e) => e.project || "(none)")).size).toBe(16);
    expect(res.environments.filter((e) => e.name === "dev")).toHaveLength(4);
    expect(res.environments.filter((e) => e.kind === DeployEnvironmentKind.LOCAL)).toHaveLength(2);
    const maya = res.members.find((m) => m.email === "maya@example.com");
    expect(maya?.environmentGrants).toHaveLength(8);
    expect(res.grantable).toContain("token:write");
  });
});

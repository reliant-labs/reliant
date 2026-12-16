// @vitest-environment node
// The workflow catalog, end users, webhook endpoints and usage: each call
// reaches its rpc with the request the SDK's parameters describe, and its
// response comes back as plain values (Dates, numbers, records).
import { describe, expect, it } from "vitest";
import { Engine } from "./engine.js";
import { FakeEngine } from "./test/fake-engine.js";

function setup() {
  const fake = new FakeEngine();
  return { fake, engine: new Engine({ apiKey: "rlat_app", fetch: fake.fetch }) };
}

describe("workflows", () => {
  it("publishes one YAML document, or a bundle of files, and reads it back", async () => {
    const { fake, engine } = setup();
    const one = await engine.workflows.publish({ workflow: "name: triage\nsequence: []\n", promote: ["prod"] });
    expect(one).toMatchObject({ created: true, version: { name: "triage", version: 1, labels: ["prod"] } });
    expect(one.version.createdAt).toBeInstanceOf(Date);

    const two = await engine.workflows.publish({
      name: "triage",
      files: { workflows: { "triage.yaml": "name: triage\n", "child.yaml": "name: child\n" }, presets: { "p.yaml": "x" } },
      description: "with a child",
    });
    expect(two.version.version).toBe(2);
    expect(fake.calls("PublishWorkflow")).toHaveLength(2);

    expect((await engine.workflows.get("triage")).version.version).toBe(2);
    expect((await engine.workflows.deprecate("triage", 1, "superseded")).deprecated).toBe(true);
    expect((await engine.workflows.promote("triage", 2, "prod")).version.labels).toContain("prod");
    expect(await engine.workflows.validate({ workflow: "name: x\n", name: "x" })).toMatchObject({ valid: true, name: "x" });
  });

  it("names the publish's single file after the workflow", async () => {
    const { fake, engine } = setup();
    await engine.workflows.publish({ name: "triage", workflow: "name: triage\n" });
    expect(fake.versions.get("triage")).toHaveLength(1);
  });

  it("takes exactly one of workflow and files", async () => {
    const { engine } = setup();
    await expect(engine.workflows.publish({})).rejects.toThrow(/exactly one/);
    await expect(
      engine.workflows.publish({ workflow: "a", files: { workflows: {} } }),
    ).rejects.toThrow(/exactly one/);
  });
});

describe("endUsers", () => {
  it("upserts, gets by either id, lists and deletes", async () => {
    const { engine } = setup();
    const { endUser, created } = await engine.endUsers.upsert("cust_1", { displayName: "Ada", metadata: { plan: "pro" } });
    expect(created).toBe(true);
    expect(endUser).toMatchObject({ externalId: "cust_1", displayName: "Ada", metadata: { plan: "pro" } });
    expect((await engine.endUsers.get("cust_1")).id).toBe(endUser.id);
    expect((await engine.endUsers.get({ id: endUser.id })).externalId).toBe("cust_1");
    expect((await engine.endUsers.list()).endUsers).toHaveLength(1);
    expect(await engine.endUsers.delete({ externalId: "cust_1" })).toEqual({ endUserId: endUser.id, revokedTokens: 0 });
    await expect(engine.endUsers.get("cust_1")).rejects.toMatchObject({ code: "not_found" });
  });

  it("mints a session token with its scopes and lifetime", async () => {
    const { engine } = setup();
    const before = Date.now();
    const t = await engine.endUsers.createSessionToken("cust_1", { scopes: ["runs:read"], ttlMs: 60_000 });
    expect(t.token).toMatch(/^rlat_/);
    expect(t.scopes).toEqual(["runs:read"]);
    expect(t.expiresAt!.getTime()).toBeGreaterThanOrEqual(before + 59_000);
    expect(t.expiresAt!.getTime()).toBeLessThanOrEqual(Date.now() + 61_000);
  });
});

describe("webhookEndpoints", () => {
  it("creates with its secret, updates, rotates, lists and deletes", async () => {
    const { engine } = setup();
    const { endpoint, secret } = await engine.webhookEndpoints.create({
      url: "https://acme.example/hooks",
      eventTypes: ["run.completed"],
    });
    expect(secret).toMatch(/^whsec_/);
    expect(endpoint).toMatchObject({ url: "https://acme.example/hooks", eventTypes: ["run.completed"], enabled: true });
    expect(endpoint.disabledReason).toBeUndefined();

    const updated = await engine.webhookEndpoints.update(endpoint.id, { enabled: false, eventTypes: [] });
    expect(updated).toMatchObject({ enabled: false, eventTypes: [], url: "https://acme.example/hooks" });
    expect((await engine.webhookEndpoints.rotateSecret(endpoint.id, { overlapMs: 0 })).secret).toMatch(/^whsec_/);
    expect(await engine.webhookEndpoints.list()).toHaveLength(1);
    expect((await engine.webhookEndpoints.get(endpoint.id)).id).toBe(endpoint.id);
    expect((await engine.webhookEndpoints.listDeliveries(endpoint.id, { status: "failed" })).deliveries).toEqual([]);
    await engine.webhookEndpoints.delete(endpoint.id);
    expect(await engine.webhookEndpoints.list()).toHaveLength(0);
  });
});

describe("usage", () => {
  it("reads rows with costs as bigint nanos", async () => {
    const { engine } = setup();
    const { rows } = await engine.usage.get({
      groupBy: ["end_user"],
      start: new Date("2026-11-01T00:00:00Z"),
      end: new Date("2026-12-01T00:00:00Z"),
    });
    expect(rows).toEqual([
      expect.objectContaining({ endUser: "cust_8812", llmCalls: 3, totalCostUsdNanos: 5_200_000n }),
    ]);
  });

  it("exports a file in chunks", async () => {
    const { engine } = setup();
    let text = "";
    for await (const chunk of engine.usage.export({
      groupBy: ["end_user"],
      start: new Date("2026-11-01T00:00:00Z"),
      end: new Date("2026-12-01T00:00:00Z"),
      format: "csv",
    })) {
      text += new TextDecoder().decode(chunk);
    }
    expect(text).toBe("end_user,total_cost_usd_nanos\ncust_8812,5200000\n");
  });
});

// Copyright (c) 2026 Reliant Labs

import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";

import { MlEarlyAccessService } from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";
import { VulnerabilityService } from "@/gen/controlplane/services/vulnerability/v1/vulnerability_pb";

// Tokenize comments and strings atomically so their braces and RPC-like text
// cannot affect block boundaries. RPCs without an option block still count.
function extractRpcs(source: string) {
  const tokens = (source.match(/\/\/[^\n]*|\/\*[\s\S]*?\*\/|"(?:\\[\s\S]|[^"\\])*"|'(?:\\[\s\S]|[^'\\])*'|[A-Za-z_][A-Za-z_0-9]*|[^\s]/g) ?? [])
    .filter((token) => !token.startsWith("//") && !token.startsWith("/*"));
  const rpcs: { name: string; auth: string[] }[] = [];
  for (let i = 0; i < tokens.length; i++) {
    if (tokens[i] !== "rpc") continue;
    const name = tokens[++i];
    while (i < tokens.length && tokens[i] !== "{" && tokens[i] !== ";") i++;
    if (i === tokens.length) throw new Error(`Unterminated RPC ${name}`);
    const auth: string[] = [];
    if (tokens[i] === "{") {
      let depth = 1;
      while (++i < tokens.length) {
        if (tokens[i] === "{") depth++;
        if (tokens[i] === "}" && --depth === 0) break;
        if (tokens[i] === "auth_required" && tokens[i + 1] === ":") auth.push(tokens[i + 2]);
      }
      if (depth !== 0) throw new Error(`Unterminated RPC ${name}`);
    }
    rpcs.push({ name, auth });
  }
  return rpcs;
}

// Removing a UI does not retire the control-plane clients it used. Check the
// generated descriptors as well as the authentication declarations in their input.
describe("retained control-plane contracts", () => {
  it("extracts every RPC regardless of formatting and nested option braces", () => {
    const source = `service Fixture {
      // rpc Commented(Request) returns (Response) { auth_required: true }
      rpc First(Request) returns (Response) { option (custom.option) = {
        nested: { deeper: { text: "} rpc Fake(Request) {" } }
  }
        ; option (forge.v1.method) = { auth_required: true }; }
\trpc\nSecond (Request) returns (Response)
{ option (forge.v1.method) = { /* } auth_required: false */ auth_required: true }; }
      rpc Public(Request) returns (Response) { option (forge.v1.method) = { auth_required: false }; }
      rpc Missing(Request) returns (Response);
    }`;
    expect(extractRpcs(source)).toEqual([
      { name: "First", auth: ["true"] },
      { name: "Second", auth: ["true"] },
      { name: "Public", auth: ["false"] },
      { name: "Missing", auth: [] },
    ]);
  });
  it("retains the ML read clients and every RPC's authentication declaration", () => {
    for (const name of ["getMlFleet", "getMlPool", "getMlNode", "getMlDevice", "getMlModel", "getMlRun"]) {
      expect(MlEarlyAccessService.method).toHaveProperty(name);
    }
    for (const service of ["ml_early_access", "vulnerability"]) {
      const source = readFileSync(`../../proto-vendor/controlplane/services/${service}/v1/${service}.proto`, "utf8");
      const rpcs = extractRpcs(source);
      expect(rpcs.length).toBeGreaterThan(0);
      for (const rpc of rpcs) expect(rpc.auth, `${service}.${rpc.name}`).toEqual(["true"]);
    }
    expect(VulnerabilityService.method).toHaveProperty("getVulnerabilityPortfolio");
  });
});

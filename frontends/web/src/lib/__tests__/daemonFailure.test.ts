// @vitest-environment node
// Copyright (c) 2026 Reliant Labs
import { BinaryWriter } from "@bufbuild/protobuf/wire";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";

import { daemonCommandFailure, MAX_DAEMON_MESSAGE, sanitizeDaemonMessage } from "../daemonFailure";

function errorInfo(reason: string, metadata: Record<string, string>): Uint8Array {
  const w = new BinaryWriter().uint32(10).string(reason).uint32(18).string("reliantlabs.io");
  for (const [k, v] of Object.entries(metadata)) {
    w.uint32(26).bytes(new BinaryWriter().uint32(10).string(k).uint32(18).string(v).finish());
  }
  return w.finish();
}

// What the server answers for the failure a 1.9.0 machine reported.
const SKEW_TEXT =
  'forge command failed: exit 1: this forge is v1.0.17, but /Users/hannah/app/forge.yaml wants forge_version v1.29.1, and that forge could not be obtained: exec: "go": executable file not found in $PATH';

function reasoned(reason: string, message: string, ...details: { type: string; value: Uint8Array }[]): ConnectError {
  const err = new ConnectError(message, Code.FailedPrecondition, new Headers({ "x-forge-error-reason": reason }));
  err.details.push(...details);
  return err;
}

describe("daemonCommandFailure", () => {
  it("reads machine_forge_too_old with both versions and the machine", () => {
    const err = reasoned("machine_forge_too_old", SKEW_TEXT, {
      type: "google.rpc.ErrorInfo",
      value: errorInfo("MACHINE_FORGE_TOO_OLD", {
        machine_forge_version: "v1.0.17",
        project_forge_version: "v1.29.1",
        daemon_id: "daemon-1",
      }),
    });
    expect(daemonCommandFailure(err)).toEqual({
      kind: "machine-forge-too-old",
      machineForge: "v1.0.17",
      projectForge: "v1.29.1",
      daemonId: "daemon-1",
      detail: SKEW_TEXT,
    });
  });

  it("still says the machine is too old when the detail is missing", () => {
    const failure = daemonCommandFailure(reasoned("machine_forge_too_old", SKEW_TEXT));
    expect(failure?.kind).toBe("machine-forge-too-old");
    expect(failure && "machineForge" in failure ? failure.machineForge : "x").toBeUndefined();
  });

  it("reads forge_command_failed as the machine's own words", () => {
    const text = "forge command failed: exit 1: deploy/kcl/dev/main.k:3: undefined name";
    expect(daemonCommandFailure(reasoned("forge_command_failed", text))).toEqual({ kind: "failed", detail: text });
  });

  it("claims nothing else: an outage, another reason, or the prose with no reason", () => {
    expect(daemonCommandFailure(new ConnectError("no daemon connected", Code.Unavailable))).toBeNull();
    expect(daemonCommandFailure(reasoned("no_daemon", "no machine"))).toBeNull();
    expect(daemonCommandFailure(new ConnectError(SKEW_TEXT, Code.FailedPrecondition))).toBeNull();
    expect(daemonCommandFailure(null)).toBeNull();
  });
});

describe("sanitizeDaemonMessage", () => {
  it("drops terminal escapes and control characters, keeping lines", () => {
    expect(sanitizeDaemonMessage("\u001b[31merror\u001b[0m: bad\u0007\nnext\tline")).toBe("error: bad\nnext\tline");
  });

  it("redacts what looks like a credential", () => {
    const out = sanitizeDaemonMessage(
      [
        "GET https://alice:hunter2@example.com/x",
        "Authorization: Bearer abcdefghijklmnop",
        "GITHUB_TOKEN=ghp_abcdefghijklmnopqrstuvwxyz0123",
        'api_key: "s3cr3tvalue"',
        "token sk-ant-abcdefghijklmnopqrstuv",
      ].join("\n"),
    );
    for (const secret of ["hunter2", "abcdefghijklmnop", "ghp_", "s3cr3tvalue", "sk-ant-"]) {
      expect(out).not.toContain(secret);
    }
    expect(out).toContain("https://[redacted]@example.com/x");
    expect(out).toContain("GITHUB_TOKEN=[redacted]");
  });

  it.each([
    ["password='hunter2'", "password=[redacted]"],
    ["PASSWORD='hunter2 with spaces,; more' exit 1", "PASSWORD=[redacted] exit 1"],
    ['password="hunter2 with spaces,; more" exit 1', "password=[redacted] exit 1"],
    ['{"api_key":"hunter2"}', '{"api_key":[redacted]}'],
    [
      '{"api_key": "hunter2", "password": "another secret", "status": "failed"}',
      '{"api_key": [redacted], "password": [redacted], "status": "failed"}',
    ],
    ["{'secret': 'hunter2 with spaces'}", "{'secret': [redacted]}"],
    [String.raw`{"token":"hunter2\"still secret"}`, '{"token":[redacted]}'],
    [String.raw`secret='hunter2\'still secret'`, "secret=[redacted]"],
  ])("redacts complete quoted credentials in %s", (input, expected) => {
    expect(sanitizeDaemonMessage(input)).toBe(expected);
  });

  it.each([
    ['password="hunter2', "password=[redacted]"],
    ["password='hunter2", "password=[redacted]"],
    ['{"api_key":"hunter2', '{"api_key":[redacted]'],
    ["{'secret': 'hunter2", "{'secret': [redacted]"],
    ['password="hunter2 with spaces,; more\nnext line', "password=[redacted]"],
    ["password='hunter2 with spaces,; more\nnext line", "password=[redacted]"],
    [String.raw`{"token":"hunter2\"still secret`, '{"token":[redacted]'],
    [String.raw`secret='hunter2\'still secret`, "secret=[redacted]"],
    ['{"token":"hunter2' + "\\", '{"token":[redacted]'],
    ["secret='hunter2" + "\\", "secret=[redacted]"],
  ])("redacts unterminated quoted credentials through the end in %s", (input, expected) => {
    expect(sanitizeDaemonMessage(input)).toBe(expected);
  });

  it("keeps paths and versions, which are the point", () => {
    expect(sanitizeDaemonMessage(SKEW_TEXT)).toBe(SKEW_TEXT);
  });

  it("caps the length", () => {
    const out = sanitizeDaemonMessage("x".repeat(MAX_DAEMON_MESSAGE + 500));
    expect(out.startsWith("x".repeat(MAX_DAEMON_MESSAGE))).toBe(true);
    expect(out).toMatch(/cut at 4000 characters\)$/);
  });
});

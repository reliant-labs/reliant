// Copyright (c) 2026 Reliant Labs

import { describe, expect, it } from "vitest";

import { ProjectAppDeletionStatus } from "@/gen/reliant/v1/project_pb";

import { deletedProjectsMatching, restoreReport } from "../restore";

const app = (name: string, status: ProjectAppDeletionStatus, message = "") => ({ app: name, status, message });

describe("restoreReport", () => {
  it("is complete, with no word of apps or automations, when there were none", () => {
    expect(restoreReport("notes", 0, [])).toEqual({ title: "Restored notes", lines: ["Its chats and automations are back."], complete: true });
  });

  it("is complete when an app's deletion was already cancelled before restoring the project", () => {
    // The RPC maps the internal not-scheduled outcome to CANCELLED as well.
    const report = restoreReport("notes", 0, [app("web", ProjectAppDeletionStatus.CANCELLED)]);
    expect(report).toEqual({
      title: "Restored notes",
      lines: [
        "Its chats and automations are back.",
        "The deletion of web that came with the project is cancelled. Restoring doesn’t restart environments the delete stopped: start them from the app’s page.",
        "An app that was already purged is gone for good, and isn’t named here.",
      ],
      complete: true,
    });
  });

  it("names every app that is back together, and each that is not with why", () => {
    const report = restoreReport("notes", 1, [
      app("web", ProjectAppDeletionStatus.CANCELLED),
      app("api", ProjectAppDeletionStatus.CANCELLED),
      app("jobs", ProjectAppDeletionStatus.CANCELLED),
      app("promo", ProjectAppDeletionStatus.PURGE_STARTED),
      app("ledger", ProjectAppDeletionStatus.PENDING, "the control plane could not be reached; Reliant keeps trying"),
      app("shop", ProjectAppDeletionStatus.FAILED, "the control plane refused"),
    ]);
    expect(report.complete).toBe(false);
    expect(report.lines).toEqual([
      "Its chats and automations are back.",
      "1 automation the delete paused is on again.",
      "The deletions of web, api and jobs that came with the project are cancelled. Restoring doesn’t restart environments the delete stopped: start them from each app’s page.",
      "promo can’t come back: its purge has already started.",
      "ledger is not back yet: Reliant couldn’t reach the control plane, and keeps trying.",
      "shop did not come back: the control plane refused",
      "An app that was already purged is gone for good, and isn’t named here.",
    ]);
  });
});

describe("deletedProjectsMatching", () => {
  const projects = [
    { name: "notes", path: "/home/me/code/notes" },
    { name: "ledger", path: "/home/me/work/ledger", remoteUrl: "https://github.com/acme/ledger", description: "Accounts" },
  ];

  it.each([
    ["", ["notes", "ledger"]],
    ["NOTES", ["notes"]],
    ["acme accounts", ["ledger"]],
    ["notes acme", []],
  ])("matches %j on name, folder, remote or description", (query, names) => {
    expect(deletedProjectsMatching(projects, query).map((p) => p.name)).toEqual(names);
  });
});

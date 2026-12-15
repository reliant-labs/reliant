/**
 * What a new chat is started on (lib/chatScope.ts): the default follows the
 * shell; each project and group is labelled by what starting there does to
 * the chat's machine.
 */
import { describe, expect, it } from "vitest";

import { ProjectInstallState } from "@/gen/reliant/v1/project_pb";

import {
  defaultChatScope,
  groupCheckoutLabel,
  groupMemberCheckout,
  groupMembers,
  listOfNames,
  memberCheckout,
  projectCheckoutLabel,
} from "../chatScope";

const repo = (id: string, name = id) => ({ id, name, remote_url: `https://github.com/acme/${name}` });
const folder = (id: string, name = id) => ({ id, name });
const row = (project_id: string, daemon_id: string, install_state: ProjectInstallState) => ({ project_id, daemon_id, install_state });

describe("defaultChatScope", () => {
  const groups = [
    { id: "g-platform", memberIds: ["p1", "p2"] },
    { id: "g-empty", memberIds: [] },
  ];

  it("is the shell's group when it is on one", () => {
    expect(defaultChatScope({ shellGroupId: "g-platform", groups, projectId: "p9" })).toEqual({ kind: "group", groupId: "g-platform" });
  });

  it("trusts the shell's group until the list answers", () => {
    expect(defaultChatScope({ shellGroupId: "g-new", groups: undefined, projectId: "p9" })).toEqual({ kind: "group", groupId: "g-new" });
  });

  it("is the current project off groups, or on a group with nothing to work in, or one gone", () => {
    expect(defaultChatScope({ shellGroupId: null, groups, projectId: "p9" })).toEqual({ kind: "project", projectId: "p9" });
    expect(defaultChatScope({ shellGroupId: "g-empty", groups, projectId: "p9" })).toEqual({ kind: "project", projectId: "p9" });
    expect(defaultChatScope({ shellGroupId: "g-gone", groups, projectId: "p9" })).toEqual({ kind: "project", projectId: "p9" });
    expect(defaultChatScope({ shellGroupId: null, groups, projectId: null })).toBeNull();
  });
});

describe("checkout labels", () => {
  const installs = [
    row("p1", "d1", ProjectInstallState.INSTALLED),
    row("p2", "d1", ProjectInstallState.INSTALLING),
    row("p3", "d2", ProjectInstallState.INSTALLED),
    row("p4", "d2", ProjectInstallState.INSTALLED),
  ];

  it("reads each project on the machine", () => {
    expect(memberCheckout(installs, repo("p1"), "d1")).toBe("checked_out");
    expect(memberCheckout(installs, repo("p2"), "d1")).toBe("cloning");
    expect(memberCheckout(installs, repo("p3"), "d1")).toBe("will_clone");
    expect(memberCheckout(installs, folder("p4"), "d1")).toBe("folder_elsewhere");
    // No checkout recorded anywhere, or no machine yet: the server decides.
    expect(memberCheckout(installs, repo("p5"), "d1")).toBe("unknown");
    expect(memberCheckout(installs, repo("p1"), undefined)).toBe("unknown");
  });

  it("clones a group member with no checkout recorded anywhere: the server only attaches one checked out there", () => {
    expect(groupMemberCheckout(installs, repo("p5"), "d1")).toBe("will_clone");
    // A plain folder with no record cannot be put anywhere; no machine yet decides nothing.
    expect(groupMemberCheckout(installs, folder("p5"), "d1")).toBe("unknown");
    expect(groupMemberCheckout(installs, repo("p5"), undefined)).toBe("unknown");
    // Everything else reads as memberCheckout does.
    expect(groupMemberCheckout(installs, repo("p1"), "d1")).toBe("checked_out");
    expect(groupMemberCheckout(installs, repo("p2"), "d1")).toBe("cloning");
    expect(groupMemberCheckout(installs, repo("p3"), "d1")).toBe("will_clone");
    expect(groupMemberCheckout(installs, folder("p4"), "d1")).toBe("folder_elsewhere");
  });

  it("says what starting on a project does", () => {
    expect(projectCheckoutLabel("checked_out")).toEqual({ text: "Checked out", tone: "ok", blocked: false });
    expect(projectCheckoutLabel("will_clone").text).toBe("Will be cloned");
    expect(projectCheckoutLabel("folder_elsewhere").blocked).toBe(true);
    expect(projectCheckoutLabel("unknown").text).toBe("");
  });

  it("says what starting on a group does", () => {
    const m = (name: string, checkout: Parameters<typeof projectCheckoutLabel>[0]) => ({ id: name, name, checkout });
    expect(groupCheckoutLabel([m("forge", "checked_out"), m("reliant", "checked_out")])).toEqual({ text: "All checked out", tone: "ok", blocked: false });
    expect(groupCheckoutLabel([m("reliant", "checked_out"), m("landing-page", "will_clone")]).text).toBe("landing-page will be cloned");
    expect(groupCheckoutLabel([m("a", "will_clone"), m("b", "cloning")]).text).toBe("2 will be cloned");
    expect(groupCheckoutLabel([m("notes", "folder_elsewhere"), m("b", "will_clone")])).toEqual({ text: "notes is a folder elsewhere", tone: "muted", blocked: true });
    expect(groupCheckoutLabel([]).blocked).toBe(true);
  });
});

describe("helpers", () => {
  it("lists a group's members the person can see, in group order", () => {
    const projects = [repo("p1", "reliant"), repo("p2", "forge")];
    expect(groupMembers({ memberIds: ["p2", "p-hidden", "p1"] }, projects).map((p) => p.name)).toEqual(["forge", "reliant"]);
  });

  it("joins names", () => {
    expect(listOfNames(["a"])).toBe("a");
    expect(listOfNames(["a", "b"])).toBe("a and b");
    expect(listOfNames(["forge", "reliant", "control-plane"])).toBe("forge, reliant and control-plane");
  });
});

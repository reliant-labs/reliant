import { Code, ConnectError } from "@connectrpc/connect";
import { expect, it } from "vitest";
import { describeMachineFolderError } from "../machineFolderErrors";
it("explains offline machines and preserves specific server refusals", () => {
  expect(describeMachineFolderError(new ConnectError("no daemon connected", Code.Unavailable), "Laptop")).toContain("Laptop is offline");
  expect(describeMachineFolderError(new ConnectError("Folder belongs to another project", Code.AlreadyExists), "Laptop")).toBe("Folder belongs to another project");
  expect(describeMachineFolderError(new ConnectError("Folder does not exist", Code.NotFound), "Laptop")).toBe("Folder does not exist");
});
it("calls a machine that refuses while it cleans up a workspace busy, not offline", () => {
  const recovering = new ConnectError(
    "workspace recovery finalization in progress; retry this operation",
    Code.Unavailable,
    new Headers({ "x-forge-error-reason": "worktree_recovering" }),
  );
  const message = describeMachineFolderError(recovering, "Laptop");
  expect(message).toContain("Laptop is busy");
  expect(message).not.toContain("offline");
});

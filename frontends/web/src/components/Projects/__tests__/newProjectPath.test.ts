import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";

import {
  expandHome,
  folderNameFor,
  isMissingFolderError,
  listedNames,
  newFolderName,
  projectsFolderIn,
  takenNames,
} from "../newProjectPath";

describe("folderNameFor", () => {
  it.each([
    ["My App", "my-app"],
    ["  Crème brûlée  ", "creme-brulee"],
    ["../../etc", "etc"],
    [".hidden", "hidden"],
    ["a/b\\c:d*e?f", "a-b-c-d-e-f"],
    ["trailing dot.", "trailing-dot"],
    ["CON", "con-project"],
    ["com1.txt", "com1-txt-project"],
    ["日本語 メモ", "日本語-メモ"],
    ["🚀", ""],
  ])("%s → %s", (name, folder) => {
    expect(folderNameFor(name)).toBe(folder);
  });

  it("is bounded", () => {
    expect(folderNameFor("a".repeat(200))).toHaveLength(48);
  });
});

describe("newFolderName", () => {
  it("numbers a taken name", () => {
    expect(newFolderName("Shop", new Set(["shop", "shop-2"]))).toBe("shop-3");
  });
  it("avoids another project's name when the person gave none", () => {
    expect(newFolderName("", new Set(), ["My-App"])).toBe("my-app-2");
    expect(newFolderName("my app", new Set(), ["My-App"])).toBe("my-app");
  });
  it("falls back when nothing of the name can be a folder", () => {
    expect(newFolderName("🚀", new Set())).toBe("my-app");
  });
});

describe("takenNames", () => {
  it("counts what is there and projects recorded there, ignoring case and separators", () => {
    const taken = takenNames("C:\\Users\\sam\\Projects", ["Docs"], ["c:/users/sam/projects/Shop", "C:\\elsewhere\\api"]);
    expect([...taken].sort()).toEqual(["docs", "shop"]);
  });
});

describe("home folders", () => {
  it("joins in the machine's own separator, and refuses an answer that is not a path", () => {
    expect(projectsFolderIn("/Users/sam")).toBe("/Users/sam/Projects");
    expect(projectsFolderIn("C:\\Users\\sam")).toBe("C:\\Users\\sam\\Projects");
    expect(projectsFolderIn("")).toBeNull();
    expect(projectsFolderIn(undefined)).toBeNull();
    expect(projectsFolderIn("~")).toBeNull();
  });
  it("expands ~", () => {
    expect(expandHome("~/code/x", "/home/sam")).toBe("/home/sam/code/x");
    expect(expandHome("~", "/home/sam")).toBe("/home/sam");
    expect(expandHome("~/x", undefined)).toBe("~/x");
    expect(expandHome("~other/x", "/home/sam")).toBe("~other/x");
  });
});

describe("listings", () => {
  it("tells a missing folder from a missing machine", () => {
    expect(isMissingFolderError(new ConnectError("path not found on this machine", Code.NotFound))).toBe(true);
    expect(isMissingFolderError(new ConnectError("machine not found", Code.NotFound))).toBe(false);
    expect(isMissingFolderError(new ConnectError("offline", Code.Unavailable))).toBe(false);
  });
  it("refuses another machine's listing", () => {
    expect(listedNames({ daemonId: "a", entries: [{ name: "x" }] }, "a")).toEqual(["x"]);
    expect(() => listedNames({ entries: [] }, "a")).toThrow(/cannot browse/);
  });
});

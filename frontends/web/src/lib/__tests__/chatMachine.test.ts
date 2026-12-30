// Copyright (c) 2025 Reliant Labs
import { describe, expect, it } from "vitest";

import { DaemonStatus } from "@/gen/reliant/v1/daemon_registry_pb";
import { ProjectInstallState } from "@/gen/reliant/v1/project_pb";
import {
  automaticChoice,
  DEFAULT_MACHINE,
  isAutomatic,
  LEAST_BUSY_MACHINE,
  machineOfChoice,
  namedMachine,
  NO_MACHINE,
  chatMachineOptions,
  chatMoveBlock,
  chatMoveTarget,
  continueBranchPoint,
  defaultChatMachine,
  defaultMachineDaemon,
  hasMachine,
  installedDaemonIds,
  isUsableMachineForChat,
  startOptionsForMachine,
} from "../chatMachine";

const machine = (status: DaemonStatus, daemonId = "d1", hostname = "laptop", daemonType = "self_hosted") => ({
  daemonId,
  hostname,
  status,
  daemonType,
});

const EVERY_STATUS = [
  DaemonStatus.ACTIVE,
  DaemonStatus.IDLE,
  DaemonStatus.PENDING,
  DaemonStatus.SUSPENDED,
  DaemonStatus.DISCONNECTED,
  DaemonStatus.FAILED,
  DaemonStatus.UNSPECIFIED,
];

describe("hasMachine", () => {
  it("counts every machine the user has, whatever state it is in right now", () => {
    expect(hasMachine([])).toBe(false);
    for (const status of EVERY_STATUS) {
      expect(hasMachine([machine(status)])).toBe(true);
    }
  });
});

describe("isUsableMachineForChat", () => {
  it("counts a machine that serves a chat now, once it is up, or after a send wakes it", () => {
    expect(isUsableMachineForChat(machine(DaemonStatus.ACTIVE))).toBe(true);
    expect(isUsableMachineForChat(machine(DaemonStatus.IDLE))).toBe(true);
    expect(isUsableMachineForChat(machine(DaemonStatus.SUSPENDED))).toBe(true);
    // Starting: provisioning, or restarting during a release. It comes up by
    // itself; nothing has to wake it.
    expect(isUsableMachineForChat(machine(DaemonStatus.PENDING))).toBe(true);
  });

  it("does not count a machine offline, failed or unknown", () => {
    expect(isUsableMachineForChat(machine(DaemonStatus.DISCONNECTED))).toBe(false);
    expect(isUsableMachineForChat(machine(DaemonStatus.FAILED))).toBe(false);
    expect(isUsableMachineForChat(machine(DaemonStatus.UNSPECIFIED))).toBe(false);
  });
});

describe("defaultChatMachine", () => {
  it("is the user's machine whenever they have one, asleep included", () => {
    expect(defaultChatMachine({ daemons: [machine(DaemonStatus.ACTIVE)], loading: false })).toBe(DEFAULT_MACHINE);
    expect(defaultChatMachine({ daemons: [machine(DaemonStatus.SUSPENDED)], loading: false })).toBe(DEFAULT_MACHINE);
  });

  // Prod, 2026-10-09 22:17:30 UTC: the user's only machine was restarting
  // under a release (registry phase provisioning → PENDING). The new chat
  // defaulted to No machine, StartChat persisted chats.no_machine, and the
  // chat said "No machine" for good, while the Files tab and the terminal —
  // which resolve the machine per request — worked again 20 s later when the
  // daemon re-registered. A machine that is not up yet is a wait, not an
  // absence.
  it("is the user's machine while it is starting, reconnecting or failed: never No machine", () => {
    for (const status of [DaemonStatus.PENDING, DaemonStatus.DISCONNECTED, DaemonStatus.FAILED, DaemonStatus.UNSPECIFIED]) {
      expect(defaultChatMachine({ daemons: [machine(status)], loading: false })).toBe(DEFAULT_MACHINE);
    }
  });

  it("is No machine only when the user has no machine at all", () => {
    expect(defaultChatMachine({ daemons: [], loading: false })).toBe(NO_MACHINE);
  });

  it("is No machine for a project with no checkout, whatever machines the user has, and without waiting for the list", () => {
    expect(defaultChatMachine({ daemons: [machine(DaemonStatus.ACTIVE)], loading: false, noCheckout: true })).toBe(NO_MACHINE);
    expect(defaultChatMachine({ daemons: [], loading: true, noCheckout: true })).toBe(NO_MACHINE);
    expect(defaultChatMachine({ daemons: [machine(DaemonStatus.ACTIVE)], loading: false, surface: "mobile", noCheckout: true })).toBe(NO_MACHINE);
  });

  it("decides nothing until it can know: loading, or the desktop app's own daemon still registering", () => {
    expect(defaultChatMachine({ daemons: [], loading: true })).toBeUndefined();
    expect(defaultChatMachine({ daemons: [], loading: false, awaitingBundledDaemon: true })).toBeUndefined();
  });

  it("on mobile, preselects no machine when the only machines are asleep or down (§2.5)", () => {
    for (const status of [DaemonStatus.SUSPENDED, DaemonStatus.DISCONNECTED, DaemonStatus.FAILED]) {
      expect(defaultChatMachine({ daemons: [machine(status)], loading: false, surface: "mobile" })).toBe(NO_MACHINE);
    }
    expect(defaultChatMachine({ daemons: [], loading: false, surface: "mobile" })).toBe(NO_MACHINE);
  });

  it("on mobile, is the user's machine when one is awake or starting: a starting machine needs no wake", () => {
    for (const status of [DaemonStatus.ACTIVE, DaemonStatus.IDLE, DaemonStatus.PENDING]) {
      expect(defaultChatMachine({ daemons: [machine(status)], loading: false, surface: "mobile" })).toBe(
        DEFAULT_MACHINE,
      );
    }
  });
});

describe("defaultMachineDaemon", () => {
  // Mirrors the server's default resolution (toolexec resolveDaemonID with no
  // selector), so the picker names the machine an unpinned chat lands on.
  it("prefers a connected machine, and a self-hosted one among connected", () => {
    const cloud = machine(DaemonStatus.ACTIVE, "d-cloud", "cloud", "managed");
    const laptop = machine(DaemonStatus.ACTIVE, "d-laptop", "laptop", "self_hosted");
    const asleep = machine(DaemonStatus.SUSPENDED, "d-sleep", "sleepy", "managed");
    expect(defaultMachineDaemon([asleep, cloud, laptop])?.daemonId).toBe("d-laptop");
    expect(defaultMachineDaemon([asleep, cloud])?.daemonId).toBe("d-cloud");
  });

  it("falls to a starting or asleep machine, then to any machine, and is undefined with none", () => {
    const starting = machine(DaemonStatus.PENDING, "d-start");
    const offline = machine(DaemonStatus.DISCONNECTED, "d-off");
    expect(defaultMachineDaemon([offline, starting])?.daemonId).toBe("d-start");
    expect(defaultMachineDaemon([offline])?.daemonId).toBe("d-off");
    expect(defaultMachineDaemon([])).toBeUndefined();
  });

  // Prod 2026-10: a user with a cloud machine and several chats connected their
  // laptop, and every chat moved to it. The laptop is local and connected, so
  // the router's default prefers it, but the project is installed only on the
  // cloud machine — which is where the server pins a new chat.
  describe("with the project's installs", () => {
    const cloud = machine(DaemonStatus.ACTIVE, "d-cloud", "cloud", "managed");
    const laptop = machine(DaemonStatus.ACTIVE, "d-laptop", "laptop", "self_hosted");

    it("skips a connected laptop the project is not installed on", () => {
      expect(defaultMachineDaemon([cloud, laptop], new Set(["d-cloud"]))?.daemonId).toBe("d-cloud");
    });

    it("still prefers the self-hosted machine among those that have the project", () => {
      expect(defaultMachineDaemon([cloud, laptop], new Set(["d-cloud", "d-laptop"]))?.daemonId).toBe("d-laptop");
    });

    it("names an installed machine that is asleep over a connected one without the project", () => {
      const asleep = machine(DaemonStatus.SUSPENDED, "d-cloud", "cloud", "managed");
      expect(defaultMachineDaemon([asleep, laptop], new Set(["d-cloud"]))?.daemonId).toBe("d-cloud");
    });

    it("narrows nothing when no listed machine has the project", () => {
      expect(defaultMachineDaemon([cloud, laptop], new Set(["d-gone"]))?.daemonId).toBe("d-laptop");
      expect(defaultMachineDaemon([cloud, laptop], undefined)?.daemonId).toBe("d-laptop");
    });
  });

  // Prod 2026-10-29: the owner added a CI machine and new chats followed it,
  // because "first connected" is whichever machine the list happens to put
  // first. A machine the user made their default wins over that rule.
  describe("with a default machine", () => {
    const mine = { ...machine(DaemonStatus.SUSPENDED, "d-default", "default", "managed"), isDefault: true };
    const cicd = machine(DaemonStatus.ACTIVE, "d-cicd", "cicd", "managed");
    const laptop = machine(DaemonStatus.ACTIVE, "d-laptop");

    it("names the default in any state, over connected machines", () => {
      expect(defaultMachineDaemon([cicd, laptop, mine])?.daemonId).toBe("d-default");
    });

    it("yields to a machine that has the project when the default does not", () => {
      expect(defaultMachineDaemon([cicd, mine], new Set(["d-cicd"]))?.daemonId).toBe("d-cicd");
      expect(defaultMachineDaemon([cicd, mine], new Set(["d-cicd", "d-default"]))?.daemonId).toBe("d-default");
    });

    it("falls back to the machine-state rule once the default is gone", () => {
      expect(defaultMachineDaemon([cicd, laptop])?.daemonId).toBe("d-laptop");
    });
  });
});

describe("installedDaemonIds", () => {
  const row = (project_id: string, daemon_id: string, install_state: ProjectInstallState) => ({
    project_id,
    daemon_id,
    install_state,
  });

  it("is the project's installed machines only — a clone in flight or failed has no checkout", () => {
    const ids = installedDaemonIds(
      [
        row("p1", "d-ok", ProjectInstallState.INSTALLED),
        row("p1", "d-cloning", ProjectInstallState.INSTALLING),
        row("p1", "d-failed", ProjectInstallState.FAILED),
        row("p2", "d-other", ProjectInstallState.INSTALLED),
      ],
      "p1",
    );
    expect([...(ids ?? [])]).toEqual(["d-ok"]);
  });

  it("is undefined, meaning no narrowing, with no project or no installed machine", () => {
    expect(installedDaemonIds([row("p1", "d", ProjectInstallState.INSTALLED)], undefined)).toBeUndefined();
    expect(installedDaemonIds([row("p1", "d", ProjectInstallState.INSTALLING)], "p1")).toBeUndefined();
    expect(installedDaemonIds([], "p1")).toBeUndefined();
  });
});

describe("chatMachineOptions", () => {
  it("lists online machines first, then asleep, then the rest", () => {
    const options = chatMachineOptions([
      machine(DaemonStatus.DISCONNECTED, "d-off", "old-box"),
      machine(DaemonStatus.PENDING, "d-start", "new-box"),
      machine(DaemonStatus.SUSPENDED, "d-sleep", "cloud"),
      machine(DaemonStatus.ACTIVE, "d-on", "laptop"),
    ]);
    expect(options.map((o) => o.value)).toEqual(["d-on", "d-sleep", "d-start", "d-off"]);
    expect(options.map((o) => o.usable)).toEqual([true, true, true, false]);
    expect(options[1]).toMatchObject({ label: "cloud", statusLabel: "suspended" });
  });
});

describe("Automatic", () => {
  const preview = { daemonId: "d-mine", automatic: false, leastBusyDaemonId: "d-idle", machineCount: 2 };

  it("is offered only when the project is on several machines", () => {
    expect(automaticChoice(preview)).toEqual({ daemonId: "d-idle", isDefault: false });
    expect(automaticChoice({ ...preview, automatic: true })).toEqual({ daemonId: "d-idle", isDefault: true });
    expect(automaticChoice({ ...preview, machineCount: 1 })).toBeUndefined();
    // An older server, or not answered yet.
    expect(automaticChoice(undefined)).toBeUndefined();
  });

  it("is what an unpicked machine means only without a default one", () => {
    expect(isAutomatic(LEAST_BUSY_MACHINE, { isDefault: false })).toBe(true);
    expect(isAutomatic(DEFAULT_MACHINE, { isDefault: true })).toBe(true);
    expect(isAutomatic(DEFAULT_MACHINE, { isDefault: false })).toBe(false);
    expect(isAutomatic("d1", { isDefault: true })).toBe(false);
    expect(isAutomatic(LEAST_BUSY_MACHINE, undefined)).toBe(false);
  });

  it("runs where the server says, else where the web works out", () => {
    expect(machineOfChoice(DEFAULT_MACHINE, preview, "d-web")).toBe("d-mine");
    expect(machineOfChoice(LEAST_BUSY_MACHINE, preview, "d-web")).toBe("d-idle");
    expect(machineOfChoice(DEFAULT_MACHINE, undefined, "d-web")).toBe("d-web");
    expect(machineOfChoice("d1", preview, "d-web")).toBe("d1");
    expect(machineOfChoice(NO_MACHINE, preview, "d-web")).toBeUndefined();
  });

  it("names no machine, so nothing treats it as an id", () => {
    expect(namedMachine("d1")).toBe("d1");
    for (const choice of [LEAST_BUSY_MACHINE, DEFAULT_MACHINE, NO_MACHINE, null]) expect(namedMachine(choice)).toBeUndefined();
  });
});

describe("startOptionsForMachine", () => {
  it("sends no_machine and no daemon for No machine, nothing for the default, the daemon otherwise", () => {
    expect(startOptionsForMachine(NO_MACHINE)).toEqual({ no_machine: true });
    expect(startOptionsForMachine(LEAST_BUSY_MACHINE)).toEqual({ least_busy_machine: true });
    expect(startOptionsForMachine(DEFAULT_MACHINE)).toEqual({});
    expect(startOptionsForMachine("d1")).toEqual({ daemon_id: "d1" });
  });
});

describe("continueBranchPoint", () => {
  it("is the latest stored message on the main thread", () => {
    const messages = [
      { id: "m1", thread: "chat-1" },
      { id: "m2", thread: "chat-1" },
      { id: "s1", thread: "spawn-1" },
      { id: "optimistic-user-1", thread: "chat-1" },
    ];
    expect(continueBranchPoint(messages, "chat-1")).toBe("m2");
    expect(continueBranchPoint([], "chat-1")).toBeUndefined();
  });
});

describe("chatMoveTarget", () => {
  const offline = machine(DaemonStatus.DISCONNECTED, "old", "seans-mbp-2.lan");
  const online = machine(DaemonStatus.ACTIVE, "new", "Seans-MacBook-Pro-2.local");
  const everywhere = new Set(["old", "new"]);

  it("names the connected machine with the project when the chat's machine is gone", () => {
    expect(chatMoveTarget([offline, online], "old", everywhere)?.daemonId).toBe("new");
    expect(chatMoveTarget([machine(DaemonStatus.FAILED, "old"), online], "old", everywhere)?.daemonId).toBe("new");
  });

  it("offers nothing for a machine that will come back by itself, or is up", () => {
    for (const status of [DaemonStatus.ACTIVE, DaemonStatus.IDLE, DaemonStatus.PENDING, DaemonStatus.SUSPENDED]) {
      expect(chatMoveTarget([machine(status, "old"), online], "old", everywhere)).toBeUndefined();
    }
  });

  it("offers only a connected machine that has the project", () => {
    expect(chatMoveTarget([offline, online], "old", new Set(["old"]))).toBeUndefined();
    expect(chatMoveTarget([offline, online], "old", undefined)).toBeUndefined();
    const asleep = machine(DaemonStatus.SUSPENDED, "new");
    expect(chatMoveTarget([offline, asleep], "old", everywhere)).toBeUndefined();
    expect(chatMoveTarget([offline, online], undefined, everywhere)).toBeUndefined();
    expect(chatMoveTarget([online], "old", everywhere)).toBeUndefined();
  });

  it("offers a chat in a branch workspace only the machine that owns it", () => {
    // The checkout is on one disk: SetChatDaemon refuses any other machine.
    expect(chatMoveTarget([offline, online], "old", everywhere, "old")).toBeUndefined();
    expect(chatMoveTarget([offline, online], "old", everywhere, "new")?.daemonId).toBe("new");
  });

  it("offers a chat on the main checkout any machine with the project (prod 2026-12-16)", () => {
    // The main checkout has no owner. Its chats carry the main worktree's id,
    // and refusing every chat with one hid the offer from nearly all of them.
    expect(chatMoveTarget([offline, online], "old", everywhere, undefined)?.daemonId).toBe("new");
  });

  it("prefers a machine of the same kind, then the default", () => {
    const sandbox = machine(DaemonStatus.ACTIVE, "sandbox", "a-sandbox", "managed");
    const ids = new Set(["old", "sandbox", "new"]);
    expect(chatMoveTarget([offline, sandbox, online], "old", ids)?.daemonId).toBe("new");
    const other = { ...machine(DaemonStatus.ACTIVE, "other", "zz-box"), isDefault: true };
    expect(chatMoveTarget([offline, online, other], "old", new Set(["old", "new", "other"]))?.daemonId).toBe("other");
  });
});

describe("chatMoveBlock", () => {
  const offline = machine(DaemonStatus.DISCONNECTED, "old", "laptop");
  const online = machine(DaemonStatus.ACTIVE, "new", "desktop");

  it("says the project is on none of the connected machines", () => {
    expect(chatMoveBlock([offline, online], "old", new Set(["old"]))).toEqual({ reason: "not_installed", connected: [online] });
  });

  it("says a branch workspace is on its owner alone, installed elsewhere or not", () => {
    for (const installs of [new Set(["old", "new"]), new Set(["old"])]) {
      expect(chatMoveBlock([offline, online], "old", installs, "old")).toEqual({ reason: "workspace", owner: offline });
    }
  });

  it("is nothing when the chat can move, its machine will come back, no other is connected, or installs are unknown", () => {
    expect(chatMoveBlock([offline, online], "old", new Set(["old", "new"]))).toBeUndefined();
    expect(chatMoveBlock([machine(DaemonStatus.SUSPENDED, "old"), online], "old", new Set(["old"]))).toBeUndefined();
    expect(chatMoveBlock([offline, machine(DaemonStatus.SUSPENDED, "new")], "old", new Set(["old"]))).toBeUndefined();
    expect(chatMoveBlock([offline, online], "old", undefined)).toBeUndefined();
  });
});

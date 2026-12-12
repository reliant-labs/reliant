import { afterEach, expect, it, vi } from "vitest";
import { createProjectWithResult } from "../project-queries";
import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { serviceHandlers } from "@/test/serviceTransport";
import { queryClient } from "@/lib/query-client";
const success = vi.hoisted(() => vi.fn());
vi.mock("@/lib/toast-manager", () => ({ toast: { success, error: vi.fn() } }));
afterEach(() => { setTransport(null); queryClient.clear(); });
it("sends the selected daemon and distinguishes attaching an existing project", async () => {
  const create = vi.fn(async (_request: unknown) => ({ project: { id: "p", name: "API" }, attached: true, projectDaemon: { projectId: "p", daemonId: "remote", daemonName: "Server", path: "/repo" } }));
  setTransport(mockTransport(serviceHandlers("ProjectService", { createProject: create })));
  const result = await createProjectWithResult({ name: "repo", path: "/repo", daemon_id: "remote" });
  expect(create.mock.calls[0][0]).toMatchObject({ daemonId: "remote", path: "/repo" });
  expect(result).toMatchObject({ attached: true, project: { id: "p" }, projectDaemon: { daemon_id: "remote", daemon_name: "Server" } });
  expect(success).toHaveBeenCalledWith("Added Server to existing project API");
});
it("refuses a chosen machine an older server ignored instead of reporting success", async () => {
  success.mockClear();
  const create = vi.fn(async (_request: unknown) => ({ project: { id: "p", name: "API" }, attached: false }));
  setTransport(mockTransport(serviceHandlers("ProjectService", { createProject: create })));
  await expect(createProjectWithResult({ name: "repo", path: "/repo", daemon_id: "remote" })).rejects.toThrow(/without the machine you chose/);
  expect(success).not.toHaveBeenCalled();
});
it("needs no machine echo when none was chosen", async () => {
  const create = vi.fn(async (_request: unknown) => ({ project: { id: "p", name: "API" }, attached: false }));
  setTransport(mockTransport(serviceHandlers("ProjectService", { createProject: create })));
  const result = await createProjectWithResult({ name: "repo", path: "/repo" });
  expect(result).toMatchObject({ attached: false, project: { id: "p" } });
  expect(result.projectDaemon).toBeUndefined();
});
it("creates a project with no checkout: no path and no machine sent, whatever the caller passed", async () => {
  const create = vi.fn(async (_request: unknown) => ({ project: { id: "p", name: "Ideas", noCheckout: true }, attached: false }));
  setTransport(mockTransport(serviceHandlers("ProjectService", { createProject: create })));
  const result = await createProjectWithResult({ name: "Ideas", path: "/ignored", daemon_id: "remote", no_checkout: true });
  expect(create.mock.calls[0][0]).toMatchObject({ name: "Ideas", path: "", noCheckout: true });
  expect((create.mock.calls[0][0] as { daemonId?: string }).daemonId).toBeUndefined();
  expect(result.project).toMatchObject({ id: "p", no_checkout: true });
});

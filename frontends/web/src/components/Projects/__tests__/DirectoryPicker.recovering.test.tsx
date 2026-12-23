import { render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { beforeEach, expect, it, vi } from "vitest";
import { DirectoryPicker } from "../DirectoryPicker";

const calls = vi.hoisted(() => ({ list: vi.fn() }));
vi.mock("@/hooks/useDaemonStatus", () => ({
  useDaemonStatus: () => ({ daemons: [{ daemonId: "a", hostname: "Alpha", status: 1 }] }),
}));
// A real query, so the picker's own retry options decide what happens.
vi.mock("@/hooks/file-system-service-hooks_gen", () => ({
  useListDirectory: (req: object, options: object) =>
    useQuery({ queryKey: ["list", req], queryFn: () => calls.list(req), ...options }),
  useCreateDirectory: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));

function openPicker() {
  render(
    <QueryClientProvider client={new QueryClient()}>
      <DirectoryPicker isOpen daemonId="a" onClose={() => {}} onSelect={() => {}} />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  calls.list.mockReset();
});

it("lists the folder once the machine has finished cleaning up a workspace", async () => {
  calls.list
    .mockRejectedValueOnce(
      new ConnectError(
        "workspace recovery finalization in progress; retry this operation",
        Code.Unavailable,
        new Headers({ "x-forge-error-reason": "worktree_recovering" }),
      ),
    )
    .mockResolvedValue({
      path: "/home/u",
      daemonId: "a",
      entries: [{ name: "code", path: "/home/u/code", isDirectory: true }],
    });
  openPicker();
  expect(await screen.findByText("code", {}, { timeout: 4000 })).toBeInTheDocument();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(calls.list).toHaveBeenCalledTimes(2);
});

it("says at once that an offline machine is offline", async () => {
  calls.list.mockRejectedValue(new ConnectError("no daemon connected", Code.Unavailable));
  openPicker();
  expect(await screen.findByRole("alert")).toHaveTextContent("Alpha is offline");
  expect(calls.list).toHaveBeenCalledTimes(1);
});

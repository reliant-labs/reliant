import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { toast } from "@/lib/toast-manager";
import { DirectoryPicker } from "../DirectoryPicker";

const state = vi.hoisted(() => ({ path: "" }));
vi.mock("@/hooks/useDaemonStatus", () => ({ useDaemonStatus: () => ({ daemons: [{ daemonId: "local", hostname: "This computer", status: 1 }] }) }));
vi.mock("@/hooks/file-system-service-hooks_gen", () => ({
  useListDirectory: () => ({ data: { path: state.path, entries: [], daemonId: "local" }, isFetching: false, isPlaceholderData: false }),
  useCreateDirectory: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));
vi.mock("@/lib/toast-manager", () => ({ toast: { error: vi.fn(), warning: vi.fn() } }));
beforeEach(() => vi.mocked(toast.warning).mockClear());
afterEach(() => vi.unstubAllGlobals());

function open(path: string) {
  state.path = path;
  const onSelect = vi.fn();
  render(<QueryClientProvider client={new QueryClient()}><DirectoryPicker isOpen daemonId="local" onClose={() => {}} onSelect={onSelect} /></QueryClientProvider>);
  return onSelect;
}

it("warns about a folder whose path contains a colon, and still lets it be used", () => {
  const onSelect = open("/code/a:b");
  expect(screen.getByRole("status")).toHaveTextContent("This path contains a colon");
  fireEvent.click(screen.getByText("Use this folder"));
  expect(onSelect).toHaveBeenCalledWith("/code/a:b", "local");
  expect(toast.warning).not.toHaveBeenCalled();
});

it.each(["/code/app", "C:\\code\\app"])("says nothing about %s", (path) => {
  open(path);
  expect(screen.queryByRole("status")).toBeNull();
});

it.each([["/native/a:b", 1], ["/native/app", 0]])("warns after the system dialog returned %s: %i", async (path, warnings) => {
  vi.stubGlobal("electronAPI", { selectDirectory: vi.fn().mockResolvedValue(path), getLocalDaemonId: vi.fn().mockResolvedValue("local") });
  const onSelect = open("/code/app");
  fireEvent.click(await screen.findByText("Use system dialog…"));
  await waitFor(() => expect(onSelect).toHaveBeenCalledWith(path, "local"));
  expect(toast.warning).toHaveBeenCalledTimes(warnings);
});

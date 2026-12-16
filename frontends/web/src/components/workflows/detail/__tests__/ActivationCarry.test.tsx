import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { ActivationCarrySchema } from "@/gen/reliant/v1/run_pb";
import { ActivationCarry } from "../ActivationCarry";

const state = vi.hoisted(() => ({ data: undefined as unknown, refetch: vi.fn(), mutate: vi.fn(), options: undefined as any }));
vi.mock("@/hooks/trigger-service-hooks_gen", () => ({
  useGetActivationCarry: () => ({ data: state.data, refetch: state.refetch }),
  useResetActivationCarry: (options: unknown) => {
    state.options = options;
    return { mutate: state.mutate, isPending: false };
  },
}));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

describe("an activation's carry", () => {
  it("shows nothing until a run has stored one", () => {
    state.data = { carry: create(ActivationCarrySchema, { triggerId: "t1", revision: 0n }) };
    const { container } = render(<ActivationCarry triggerId="t1" />);
    expect(container).toBeEmptyDOMElement();
  });

  it("shows what the last run saved, and resets at the revision read after a person confirms", async () => {
    state.data = {
      carry: create(ActivationCarrySchema, {
        triggerId: "t1", revision: 7n, runId: "run-9", runStatus: "failed", values: { weeks_in_exit: 1 },
        finishedAt: timestampFromDate(new Date("2026-12-14T13:00:00Z")),
      }),
    };
    render(<ActivationCarry triggerId="t1" />);
    const section = screen.getByTestId("activation-carry");
    expect(section).toHaveTextContent("Saved by run run-9 (failed)");
    expect(section).toHaveTextContent("revision 7");
    expect(section).toHaveTextContent('"weeks_in_exit": 1');
    fireEvent.click(within(section).getByRole("button", { name: "Reset" }));
    expect(state.mutate).not.toHaveBeenCalled();
    fireEvent.click(screen.getAllByRole("button", { name: "Reset" }).at(-1)!);
    await waitFor(() => expect(state.mutate).toHaveBeenCalledWith({ triggerId: "t1", expectedRevision: 7n }));
  });

  it("says a reset carry was reset", () => {
    state.data = { carry: create(ActivationCarrySchema, { triggerId: "t1", revision: 8n, resetBy: "u1", resetAt: timestampFromDate(new Date("2026-12-15T09:00:00Z")) }) };
    render(<ActivationCarry triggerId="t1" />);
    expect(screen.getByTestId("activation-carry")).toHaveTextContent("the next run starts with no previous");
    expect(screen.queryByRole("button", { name: "Reset" })).not.toBeInTheDocument();
  });
});

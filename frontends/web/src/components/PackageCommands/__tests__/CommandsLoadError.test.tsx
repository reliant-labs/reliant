import { act, screen } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";

import { renderWithQuery as render } from "../../../test/renderWithQuery";
import { DAEMON_WAIT_POLL_MS } from "../../../lib/daemon-wait";
import { CommandsLoadError } from "../CommandsLoadError";

vi.mock("../../DaemonWaitState", () => ({ DaemonWaitState: () => <p>machine wait</p> }));
vi.mock("../../NoMachineState", () => ({ NoMachineState: () => <p>no machine</p> }));

const failure = (message: string, code: Code, reason?: string) =>
  new ConnectError(message, code, reason ? new Headers({ "x-forge-error-reason": reason }) : undefined);

describe("CommandsLoadError", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it.each(["daemon_suspended", "daemon_not_connected", "daemon_interrupted"])(
    "waits on a machine that is away (%s) and asks again",
    async (reason) => {
      const onRetry = vi.fn();
      render(<CommandsLoadError error={failure("server words", Code.Unavailable, reason)} onRetry={onRetry} />);

      expect(screen.getByText("machine wait")).toBeInTheDocument();
      expect(screen.queryByText(/server words/)).toBeNull();
      await act(() => vi.advanceTimersByTimeAsync(DAEMON_WAIT_POLL_MS));
      expect(onRetry).toHaveBeenCalled();
    },
  );

  it("offers a machine when there is none", () => {
    render(<CommandsLoadError error={failure("server words", Code.FailedPrecondition, "no_daemon")} onRetry={vi.fn()} />);
    expect(screen.getByText("no machine")).toBeInTheDocument();
    expect(screen.queryByText(/server words/)).toBeNull();
  });

  it("shows any other failure and does not poll it", async () => {
    const onRetry = vi.fn();
    render(<CommandsLoadError error={failure("the machine did not answer in time", Code.DeadlineExceeded)} onRetry={onRetry} />);
    expect(screen.getByText(/did not answer in time/)).toBeInTheDocument();
    await act(() => vi.advanceTimersByTimeAsync(DAEMON_WAIT_POLL_MS * 5));
    expect(onRetry).not.toHaveBeenCalled();
  });
});

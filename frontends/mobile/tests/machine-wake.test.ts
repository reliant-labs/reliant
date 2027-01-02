import { create, toBinary } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, beforeEach, expect, it, jest } from "@jest/globals";

import { DaemonWakingSchema } from "../src/gen/reliant/v1/daemon_registry_pb";
import { retryAcrossWake } from "../src/lib/machine-wake";

beforeEach(() => {
  jest.useFakeTimers();
});
afterEach(() => {
  jest.useRealTimers();
});

const unavailable = (reason: string) =>
  new ConnectError("no daemon connected", Code.Unavailable, { "x-forge-error-reason": reason });
/** The server names the machine it woke in a detail. */
function waking(error: ConnectError) {
  const value = toBinary(DaemonWakingSchema, create(DaemonWakingSchema, { daemonId: "d" }));
  error.details = [{ type: DaemonWakingSchema.typeName, value }];
  return error;
}

it("asks again until a machine the server woke is up", async () => {
  const action = jest
    .fn<() => Promise<string>>()
    .mockRejectedValueOnce(waking(unavailable("daemon_waking")))
    .mockRejectedValueOnce(unavailable("daemon_starting"))
    .mockResolvedValueOnce("made");
  const onWaking = jest.fn();
  const result = retryAcrossWake(action, onWaking);
  await jest.advanceTimersByTimeAsync(4_000);
  await expect(result).resolves.toBe("made");
  expect(onWaking).toHaveBeenCalledTimes(1);
  expect(action).toHaveBeenCalledTimes(3);
});

it("does not wait for a machine nothing is bringing back", async () => {
  const action = jest
    .fn<() => Promise<string>>()
    .mockRejectedValue(unavailable("daemon_not_connected"));
  const onWaking = jest.fn();
  await expect(retryAcrossWake(action, onWaking)).rejects.toThrow("no daemon connected");
  expect(action).toHaveBeenCalledTimes(1);
  expect(onWaking).not.toHaveBeenCalled();
});

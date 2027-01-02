import { Code, ConnectError } from "@connectrpc/connect";

/** A refusal says what to do first; any other failure only says it did not happen. */
export function failure(error: unknown, fallback: string): string {
  const { code, rawMessage } = ConnectError.from(error);
  return (code === Code.FailedPrecondition && rawMessage) || fallback;
}

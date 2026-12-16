import { Engine, type RunEvent } from "@reliantlabs/engine";

// In the browser. getToken asks your backend for a session token
// (sessionTokenFor): it is called on every request, so it can refresh.
export async function followRun(
  runId: string,
  getToken: () => Promise<string>,
  onEvent: (event: RunEvent) => void,
): Promise<void> {
  const engine = new Engine({ sessionToken: getToken });
  for await (const event of engine.runs.events(runId)) onEvent(event);
}

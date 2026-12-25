import { Engine, isRunEvent } from "@reliantlabs/engine";

const engine = new Engine({ apiKey: process.env.RELIANT_ENGINE_KEY });

// Start a run for one of YOUR users: "cust_8812" is your id for them, and
// Engine creates the end user on first use. A retry with the same
// idempotency key returns this run instead of starting another.
const run = await engine.runs.start({
  workflow: "triage",
  endUser: "cust_8812",
  inputs: { ticket: "Refund for order #4411?" },
  idempotencyKey: "ticket-4411",
});

// Follow it. The stream reconnects and resumes after the last event it
// yielded by itself, and ends with the run.
for await (const event of engine.runs.events(run.id)) {
  console.log(event.seq, event.type);
  if (isRunEvent(event, "run.completed")) console.log("outcome:", event.payload.outcome);
}

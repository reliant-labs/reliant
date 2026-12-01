import { Engine } from "@reliantlabs/engine";

const engine = new Engine({ apiKey: process.env.RELIANT_ENGINE_KEY });

const { endpoint, secret } = await engine.webhookEndpoints.create({
  url: "https://acme.example/hooks/reliant",
  eventTypes: ["run.completed", "run.failed"],
});
// The secret is shown only now: store it where your webhook handler reads it.
console.log(`endpoint ${endpoint.id}: set RELIANT_WEBHOOK_SECRET=${secret}`);

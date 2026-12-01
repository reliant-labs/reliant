import { verifyWebhook, WebhookVerificationError } from "@reliantlabs/engine";

// A fetch-style handler: a Next.js route handler, a Cloudflare Worker, Deno or Bun.
export async function POST(request: Request): Promise<Response> {
  try {
    const { webhookId, event } = await verifyWebhook(
      await request.text(), // the raw body: a parsed and re-serialized one no longer verifies
      request.headers,
      [process.env.RELIANT_WEBHOOK_SECRET!], // during a secret rotation, list both secrets
    );
    // Delivery is at least once: skip a webhookId you have handled already.
    console.log(`${webhookId}: run ${event.runId} ${event.type}`, event.payload);
    return new Response(null, { status: 204 });
  } catch (err) {
    if (err instanceof WebhookVerificationError) return new Response(err.reason, { status: 400 });
    throw err;
  }
}

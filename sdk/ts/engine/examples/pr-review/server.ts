// The PR reviewer's HTTP server: node:http in front of app.ts.
//
//     POST /github   GitHub's webhook (pull_request, issue_comment)
//     POST /engine   Engine's webhook endpoint (setup.ts registers it)
//     GET  /healthz  200
//
// Logs are NDJSON on stdout. PORT, default 8080.

import { createServer, type IncomingMessage, type ServerResponse } from "node:http";
import { Engine } from "@reliantlabs/engine";
import { createApp } from "./app.js";
import { configFromEnv } from "./config.js";

/** GitHub caps a delivery at 25 MB. */
const MAX_BODY_BYTES = 25 * 1024 * 1024;

const config = configFromEnv(process.env);
const app = createApp({ engine: new Engine({ apiKey: config.engineKey, baseUrl: config.engineUrl }), config });

async function toRequest(req: IncomingMessage): Promise<Request> {
  const chunks: Buffer[] = [];
  let size = 0;
  for await (const chunk of req as AsyncIterable<Buffer>) {
    size += chunk.length;
    if (size > MAX_BODY_BYTES) throw new RangeError("body too large");
    chunks.push(chunk);
  }
  const headers = new Headers();
  for (const [name, value] of Object.entries(req.headers)) {
    if (value !== undefined) headers.set(name, Array.isArray(value) ? value.join(", ") : value);
  }
  return new Request(`http://${req.headers.host ?? "localhost"}${req.url ?? "/"}`, {
    method: req.method,
    headers,
    body: Buffer.concat(chunks),
  });
}

async function send(res: ServerResponse, response: Response): Promise<void> {
  const headers: Record<string, string> = {};
  response.headers.forEach((value, name) => (headers[name] = value));
  res.writeHead(response.status, headers);
  res.end(Buffer.from(await response.arrayBuffer()));
}

async function handle(req: IncomingMessage, res: ServerResponse): Promise<void> {
  const path = new URL(req.url ?? "/", "http://localhost").pathname;
  if (req.method === "GET" && path === "/healthz") return send(res, new Response("ok"));
  const route = path === "/github" ? app.github : path === "/engine" ? app.engineWebhook : undefined;
  if (!route) return send(res, new Response("not found", { status: 404 }));
  if (req.method !== "POST") return send(res, new Response("method not allowed", { status: 405 }));
  let request: Request;
  try {
    request = await toRequest(req);
  } catch {
    return send(res, new Response("body too large", { status: 413 }));
  }
  return send(res, await route(request));
}

const port = Number(process.env.PORT ?? 8080);
const server = createServer((req, res) => {
  handle(req, res).catch((err: unknown) => {
    console.log(JSON.stringify({ at: new Date().toISOString(), kind: "server_error", error: String(err) }));
    if (!res.headersSent) res.writeHead(500);
    res.end();
  });
}).listen(port, () => {
  console.log(JSON.stringify({ at: new Date().toISOString(), kind: "listening", port, repos: config.repos }));
});

// A rollout stops the old pod with SIGTERM: finish the requests in flight
// (GitHub and Engine both retry a delivery that got no answer), then exit.
for (const signal of ["SIGTERM", "SIGINT"] as const) {
  process.once(signal, () => {
    console.log(JSON.stringify({ at: new Date().toISOString(), kind: "shutdown", signal }));
    server.close(() => process.exit(0));
    server.closeIdleConnections();
  });
}

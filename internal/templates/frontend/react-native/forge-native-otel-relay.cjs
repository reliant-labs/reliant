// DEV server only. This is not authentication: anyone who can reach Metro can
// submit logs. Do not expose Metro to untrusted networks. Clients must opt in.
const { Buffer } = require("node:buffer");
const http = require("node:http");

const ROUTE = "/__forge/otel/v1/logs";
const MAX_BODY = 1024 * 1024;
const MAX_IN_FLIGHT = 8;
const TIMEOUT_MS = 5000;

function nativeOtelRelay(endpoint, next) {
  let target;
  try {
    target = new URL(endpoint);
    if (
      target.protocol !== "http:" || target.hostname !== "127.0.0.1" ||
      !target.port || target.username || target.password || target.pathname !== "/" ||
      target.search || target.hash
    ) return next;
  } catch {
    return next;
  }
  let active = 0;
  return (req, res, ...args) => {
    if (req.url !== ROUTE) return next(req, res, ...args);
    // Never drain an untrusted, potentially endless upload. Close the socket
    // after answering so keep-alive cannot leave the request body outstanding.
    const reject = (status) => {
      res.statusCode = status;
      res.setHeader("connection", "close");
      res.end();
      res.once("finish", () => req.destroy());
    };
    if (req.headers.origin !== undefined || Object.keys(req.headers).some((k) => k.startsWith("sec-fetch-"))) return reject(403);
    if (req.method !== "POST") return reject(405);
    if (req.headers["content-encoding"] !== undefined || String(req.headers["content-type"] || "").trim().toLowerCase() !== "application/json") return reject(415);
    const length = req.headers["content-length"];
    if (length !== undefined && (!/^\d+$/.test(length) || Number(length) > MAX_BODY)) return reject(413);
    if (active >= MAX_IN_FLIGHT) return reject(503);
    active++;
    let done = false;
    let upstream;
    const finish = (status) => {
      if (done) return;
      done = true;
      clearTimeout(timer);
      active--;
      if (upstream) upstream.destroy();
      if (!res.destroyed) { res.statusCode = status; res.end(); }
    };
    const timer = setTimeout(() => { finish(504); req.destroy(); }, TIMEOUT_MS);
    req.on("aborted", () => finish(400));
    req.on("error", () => finish(400));
    res.on("close", () => finish(400));
    let size = 0;
    const chunks = [];
    req.on("data", (chunk) => {
      if (done) return;
      size += chunk.length;
      if (size > MAX_BODY) {
        res.setHeader("connection", "close");
        res.once("finish", () => req.destroy());
        finish(413);
        return;
      }
      chunks.push(chunk);
    });
    req.on("end", () => {
      if (done) return;
      const body = Buffer.concat(chunks);
      try { JSON.parse(body.toString("utf8")); } catch { finish(400); return; }
      upstream = http.request({
        hostname: "127.0.0.1", port: target.port, path: "/v1/logs", method: "POST",
        headers: { "content-type": "application/json" },
        agent: false,
      }, (response) => {
        // node:http never follows redirects; do not return collector headers/body.
        const status = response.statusCode;
        response.resume();
        finish(status >= 200 && status < 300 ? status : 502);
      });
      upstream.on("error", () => finish(502));
      upstream.end(body);
    });
  };
}
module.exports = { nativeOtelRelay };

// Copyright (c) 2026 Reliant Labs

/**
 * The shop pack's PreviewStatusPage answer: an index.html in the shape forge's
 * renderer (forge/pkg/statuspage, Render) writes, so the console's preview
 * frame shows what a real one looks like. NOT rendered by forge here: the
 * <head>'s stylesheet and its Content-Security-Policy (which names that
 * stylesheet's sha256, so the page's own policy allows it) are copied
 * byte for byte from one forge render; the body is a port of the renderer's
 * template (index.html.tmpl) and its wording rules (render.go, state.go
 * OverallOf, times.go), so every sentence is one forge would write for the
 * same document: the headline is derived from the components, never a
 * literal. Refresh FORGE_STYLE and FORGE_CSP together from a new render when
 * forge's page changes, or the hash no longer matches; compare the body with
 * forge's golden pkg/statuspage/testdata/full.index.html.
 *
 * Not ported, because shop's story never needs them: the "Status
 * unavailable" page, a logo and header links, the theme-color tag, and a
 * component's "since" in its measured notice.
 */

/** forge's page stylesheet, verbatim (its sha256 is in FORGE_CSP). */
const FORGE_STYLE = ":root{color-scheme:light;--canvas:#f7f7f8;--panel:#ffffff;--line:#e4e4e9;--fg:#18181b;--body:#3f3f46;--muted:#5f5f6b;--ok:#067647;--warn:#a04d00;--bad:#c0262d;--maint:#0b5cc8;--ok-bar:#16a34a;--warn-bar:#c97a00;--bad-bar:#dc2626;--none-bar:#d4d4dc;--line-warn:#e9c46a;--line-bad:#f1a7a7;--line-maint:#9ec1ee;--focus:#0b5cc8}\n@media (prefers-color-scheme:dark){:root{color-scheme:dark;--canvas:#0a0a0f;--panel:#111118;--line:#25262f;--fg:#f4f4f5;--body:#b9b9c1;--muted:#9d9da6;--ok:#34d399;--warn:#fcd34d;--bad:#f87171;--maint:#8ab4f8;--ok-bar:#10b981;--warn-bar:#fbbf24;--bad-bar:#ef4444;--none-bar:#34353f;--line-warn:#6f571d;--line-bad:#6a2529;--line-maint:#344b6e;--focus:#8ab4f8}}\n*{box-sizing:border-box}\nbody{margin:0;background:var(--canvas);color:var(--fg);font:16px/1.5 system-ui,-apple-system,\"Segoe UI\",Roboto,\"Helvetica Neue\",Arial,sans-serif;-webkit-font-smoothing:antialiased;overflow-wrap:break-word}\n.wrap{max-width:48rem;margin:0 auto;padding:0 1.25rem}\n@media (min-width:40rem){.wrap{padding:0 1.5rem}}\na{color:var(--fg);text-decoration-color:var(--muted);text-underline-offset:.2em}\na:hover{text-decoration-color:var(--fg)}\na:focus-visible{outline:2px solid var(--focus);outline-offset:2px;border-radius:2px}\n.top{display:flex;flex-wrap:wrap;align-items:center;justify-content:space-between;gap:.75rem 1.5rem;padding-top:2.5rem;padding-bottom:2rem}\nh1{display:flex;align-items:center;gap:.625rem;margin:0;font-size:1.25rem;font-weight:600;line-height:1.3}\n.logo{display:block;height:1.5rem;width:auto}\n.links{display:flex;flex-wrap:wrap;gap:.25rem 1.25rem;list-style:none;margin:0;padding:0;font-size:.875rem}\n.links a,.foot a{color:var(--muted);text-decoration:none}\n.links a:hover,.foot a:hover{color:var(--fg);text-decoration:underline}\n.page{display:flex;flex-direction:column;gap:2.5rem;padding-bottom:4rem}\nh2{margin:0;font-size:1rem;font-weight:600;line-height:1.5}\nh3{margin:0;font-size:1rem;font-weight:600;text-wrap:balance}\n.section{display:flex;flex-direction:column;gap:.75rem}\n.s-operational{--tone:var(--ok)}.s-degraded{--tone:var(--warn)}.s-outage{--tone:var(--bad)}.s-maintenance{--tone:var(--maint)}.s-no_data{--tone:var(--muted)}\n.icon{flex:none;color:var(--tone)}\n.tone{color:var(--tone)}\n.banner{display:flex;align-items:flex-start;gap:.75rem;background:var(--panel);border:1px solid var(--line);border-radius:.75rem;padding:.25rem 1.25rem 1rem;animation:aged 1ms 120s forwards}\n.banner.s-degraded{border-color:var(--line-warn)}.banner.s-outage{border-color:var(--line-bad)}.banner.s-maintenance{border-color:var(--line-maint)}\n@keyframes aged{to{border-color:var(--line)}}\n.mark{display:grid;flex:none;margin-top:1.40625rem}\n.mark .icon{grid-area:1/1;width:1.125rem;height:1.125rem;animation:gone 1ms 120s forwards}\n.clock{grid-area:1/1;position:relative;width:1.125rem;height:1.125rem;border:2px solid;border-radius:50%;color:var(--muted);visibility:hidden;animation:shown 1ms 120s forwards}\n.clock::before{content:\"\";position:absolute;left:calc(50% - 1px);top:2px;width:2px;height:calc(50% - 2px);background:currentColor}\n.clock::after{content:\"\";position:absolute;left:calc(50% - 1px);top:calc(50% - 1px);width:calc(50% - 2px);height:2px;background:currentColor}\n.banner h2{font-size:1.125rem;line-height:1.5}\n.known{display:block;font-size:.75rem;font-weight:500;line-height:1.5;color:var(--fg);visibility:hidden;animation:shown 1ms 120s forwards}\n.said,.state,.state .icon,.measured .tone,.measured .tone .icon{animation:dim 1ms 120s forwards}\n@keyframes dim{to{color:var(--muted)}}\n.detail{margin:.25rem 0 0;font-size:.875rem;color:var(--body)}\n.detail a{color:var(--body)}\n.asof{margin:.25rem 0 0;font-size:.75rem;color:var(--muted)}\n.asof a{color:var(--body)}\n@keyframes shown{to{visibility:visible}}\n.banner.unavailable{padding:1rem 1.25rem;animation:none}\n.unavailable .mark{margin-top:.28125rem}\n.unavailable .clock{visibility:visible;animation:none}\n.reload{margin:.5rem 0 0;font-size:.875rem;color:var(--fg)}\n@keyframes gone{to{visibility:hidden}}\n.components{list-style:none;margin:0;padding:0;background:var(--panel);border:1px solid var(--line);border-radius:.75rem}\n.component{display:flex;flex-direction:column;gap:.75rem;padding:1rem 1.25rem}\n.component+.component{border-top:1px solid var(--line)}\n.row{display:flex;flex-wrap:wrap;justify-content:space-between;align-items:baseline;gap:.25rem 1rem}\n.row>div{flex:1 1 8rem;min-width:0}\n.row h3{font-weight:500}\n.desc{margin:.125rem 0 0;font-size:.875rem;color:var(--muted)}\n.state{display:flex;flex-wrap:wrap;align-items:center;gap:0 .375rem;margin:0;font-size:.875rem;color:var(--tone)}\n.note{font-size:.75rem;color:var(--muted)}\n.bars{display:flex;gap:2px;list-style:none;margin:0;padding:0;height:2.25rem}\n@media (max-width:40rem){.bars{gap:1px}}\n.bar{flex:1;min-width:1px;border-radius:1.5px}\n.b-ok{background:var(--ok-bar)}\n.b-warn{background:var(--warn-bar);clip-path:polygon(0 0,50% 22%,100% 0,100% 100%,0 100%)}\n.b-bad{background:var(--bad-bar);clip-path:polygon(0 0,50% 45%,100% 0,100% 100%,0 100%)}\n.b-none{background:var(--none-bar)}\n.b-maint{box-shadow:inset 0 -.25rem 0 var(--maint),inset 0 -.375rem 0 var(--panel)}\n.summary{display:flex;justify-content:space-between;gap:.5rem;margin:0;font-size:.75rem;color:var(--muted)}\n.uptime{color:var(--body)}\n.legend{display:flex;flex-wrap:wrap;gap:.25rem 1rem;list-style:none;margin:0;padding:0;font-size:.75rem;color:var(--muted)}\n.legend li{display:flex;align-items:center;gap:.375rem}\n.swatch{display:block;width:.375rem;height:.875rem;border-radius:1.5px}\n.notice{display:flex;flex-direction:column;gap:.25rem;background:var(--panel);border:1px solid var(--line);border-radius:.75rem;padding:1rem 1.25rem}\n.meta{margin:0;font-size:.875rem;color:var(--muted)}\n.meta .icon{vertical-align:-2px;margin-right:.25rem}\n.i-minor{color:var(--warn)}.i-major,.i-critical{color:var(--bad)}.i-critical{font-weight:600}\n.updates{display:flex;flex-direction:column;gap:1rem;list-style:none;margin:.75rem 0 0;padding:0 0 0 1rem;border-left:1px solid var(--line)}\n.ustatus{display:flex;flex-wrap:wrap;align-items:baseline;gap:0 .5rem;font-size:.875rem}\n.uword{font-weight:500}\n.u-investigating{color:var(--bad)}.u-identified{color:var(--warn)}.u-monitoring,.u-in_progress{color:var(--maint)}.u-resolved,.u-completed{color:var(--ok)}.u-scheduled{color:var(--fg)}\n.ustatus time{font-size:.75rem;color:var(--muted)}\n.updates p{margin:.25rem 0 0;font-size:.875rem;color:var(--body)}\n.empty{margin:0;font-size:.875rem;color:var(--muted)}\n.foot{border-top:1px solid var(--line)}\n.foot-in{display:flex;flex-wrap:wrap;justify-content:space-between;gap:.5rem 1.25rem;padding-top:1.5rem;padding-bottom:1.5rem;font-size:.875rem;color:var(--muted)}\n.foot p{margin:0}\n.sr{position:absolute;width:1px;height:1px;overflow:hidden;clip:rect(0 0 0 0);white-space:nowrap}\n:root{--accent:#5b21b6}\nbody{border-top:3px solid var(--accent)}\n@media print{:root{color-scheme:light;--canvas:#f7f7f8;--panel:#ffffff;--line:#e4e4e9;--fg:#18181b;--body:#3f3f46;--muted:#5f5f6b;--ok:#067647;--warn:#a04d00;--bad:#c0262d;--maint:#0b5cc8;--ok-bar:#16a34a;--warn-bar:#c97a00;--bad-bar:#dc2626;--none-bar:#d4d4dc;--line-warn:#e9c46a;--line-bad:#f1a7a7;--line-maint:#9ec1ee;--focus:#0b5cc8;--canvas:#ffffff}.banner{animation:none;border-color:var(--line)}.mark .icon{animation:none;visibility:hidden}.clock,.known{animation:none;visibility:visible}.said,.state,.state .icon,.measured .tone,.measured .tone .icon{animation:none;color:var(--muted)}.again{display:none}.bar,.swatch{-webkit-print-color-adjust:exact;print-color-adjust:exact}.component,.notice{break-inside:avoid}}\n";

/** The page's own policy, verbatim (HTML-escaped, as forge writes it). */
const FORGE_CSP = "default-src &#39;none&#39;; style-src &#39;sha256-M&#43;QlZoRf4mKKccLpT6KKraaIhEebIP2tZxSo7fQgbP0=&#39;; img-src https:; base-uri &#39;none&#39;; form-action &#39;none&#39;";

const svg = (path: string) => `<svg class="icon" width="14" height="14" viewBox="0 0 16 16" aria-hidden="true" focusable="false">${path}</svg>`;

/** forge's state icons (render.go icons), verbatim. */
const ICON: Record<PreviewState, string> = {
  operational: svg(`<path fill="currentColor" fill-rule="evenodd" d="M8 1a7 7 0 1 1 0 14A7 7 0 0 1 8 1ZM4.2 8.3 6.9 11l4.9-4.9-1.2-1.2-3.7 3.7-1.5-1.5Z"/>`),
  degraded: svg(`<path fill="currentColor" fill-rule="evenodd" d="M8 1.2 15.4 14.4H.6ZM7.1 5.6h1.8v4.3H7.1ZM7.1 11h1.8v1.8H7.1Z"/>`),
  outage: svg(`<path fill="currentColor" fill-rule="evenodd" d="M5.1 1h5.8L15 5.1v5.8L10.9 15H5.1L1 10.9V5.1ZM8 6.66 9.87 4.78 11.22 6.13 9.34 8 11.22 9.87 9.87 11.22 8 9.34 6.13 11.22 4.78 9.87 6.66 8 4.78 6.13 6.13 4.78Z"/>`),
  maintenance: svg(`<path fill="currentColor" d="M10.6 1.2a4.2 4.2 0 0 0-4.1 5.3L1.7 11.3a2.1 2.1 0 0 0 3 3l4.8-4.8a4.2 4.2 0 0 0 5.3-4.1c0-.5-.1-.9-.2-1.3l-2.5 2.5-2.3-.6-.6-2.3 2.5-2.5c-.4-.1-.8-.2-1.3-.2Z"/>`),
  no_data: svg(`<path fill="currentColor" fill-rule="evenodd" d="M8 1a7 7 0 1 1 0 14A7 7 0 0 1 8 1Zm0 2.2a4.8 4.8 0 1 0 0 9.6 4.8 4.8 0 0 0 0-9.6Z"/>`),
};

/** forge's states (statuspage.State). */
export type PreviewState = "operational" | "degraded" | "outage" | "maintenance" | "no_data";

/** A state's word (render.go label). */
const LABEL: Record<PreviewState, string> = { operational: "Operational", degraded: "Degraded", outage: "Outage", maintenance: "Under maintenance", no_data: "No data" };

export interface PreviewDay {
  /** YYYY-MM-DD, UTC. */
  date: string;
  /** 0..1, or null for no data. */
  availability: number | null;
  maintenance?: boolean;
}

export interface PreviewComponent {
  name: string;
  description?: string;
  state: PreviewState;
  /** Set by a person (an override), not measured. */
  overridden?: boolean;
  /** Daily availability, oldest first. */
  days: readonly PreviewDay[];
}

export interface PreviewUpdate {
  /** forge's status word: investigating, identified, monitoring, resolved; scheduled, in_progress, completed. */
  status: string;
  at: Date;
  body: string;
}

export interface PreviewIncident {
  id: string;
  title: string;
  impact: "minor" | "major" | "critical";
  resolved: boolean;
  components: readonly string[];
  startedAt: Date;
  resolvedAt?: Date;
  /** Oldest first, as the document holds them. */
  updates: readonly PreviewUpdate[];
}

export interface PreviewMaintenance {
  id: string;
  title: string;
  status: "scheduled" | "in_progress" | "completed";
  components: readonly string[];
  startsAt: Date;
  endsAt: Date;
  updates: readonly PreviewUpdate[];
}

export interface PreviewDocument {
  title: string;
  generatedAt: Date;
  components: readonly PreviewComponent[];
  incidents: readonly PreviewIncident[];
  maintenance: readonly PreviewMaintenance[];
}

/** The page's headline (state.go OverallOf): the worst of the components, in forge's words. */
export function overallOf(components: readonly { state: PreviewState }[]): { state: PreviewState; message: string } {
  const n = components.length;
  const count = (state: PreviewState) => components.filter((c) => c.state === state).length;
  if (n === 0) return { state: "no_data", message: "No components" };
  if (count("outage") === n) return { state: "outage", message: "Major outage" };
  if (count("outage") > 0) return { state: "outage", message: "Partial outage" };
  if (count("degraded") > 0) return { state: "degraded", message: "Degraded performance" };
  if (count("maintenance") > 0) return { state: "maintenance", message: "Maintenance in progress" };
  if (count("no_data") === n) return { state: "no_data", message: "No data yet" };
  if (count("no_data") > 0) return { state: "no_data", message: "Some systems have no recent data" };
  return { state: "operational", message: "All systems operational" };
}

const esc = (text: string) => text.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&#34;").replace(/'/g, "&#39;");
const capitalized = (text: string) => (text ? text[0].toUpperCase() + text.slice(1) : text);
const plural = (n: number, unit: string) => (n === 1 ? `1 ${unit}` : `${n} ${unit}s`);
const iso = (date: Date) => date.toISOString().replace(/\.\d{3}Z$/, "Z");

// times.go: the page's clock is UTC; a date in generated_at's year leaves the year out.
const MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];
function clock(generated: Date) {
  const day = (t: Date) => `${MONTHS[t.getUTCMonth()]} ${t.getUTCDate()}${t.getUTCFullYear() === generated.getUTCFullYear() ? "" : `, ${t.getUTCFullYear()}`}`;
  const hm = (t: Date) => `${t.getUTCHours() % 12 || 12}:${String(t.getUTCMinutes()).padStart(2, "0")}`;
  const pm = (t: Date) => (t.getUTCHours() < 12 ? "AM" : "PM");
  const at = (t: Date) => `${day(t)}, ${hm(t)} ${pm(t)} UTC`;
  const window = (from: Date, to: Date) => {
    if (from.toISOString().slice(0, 10) !== to.toISOString().slice(0, 10)) return `${day(from)}, ${hm(from)} ${pm(from)} – ${at(to)}`;
    if (pm(from) !== pm(to)) return `${day(from)}, ${hm(from)} ${pm(from)} – ${hm(to)} ${pm(to)} UTC`;
    return `${day(from)}, ${hm(from)} – ${hm(to)} ${pm(to)} UTC`;
  };
  return { day, at, window };
}

const MINUTE_MS = 60_000;
function about(ms: number): string {
  const minutes = Math.round(ms / MINUTE_MS);
  if (minutes < 5) return "a few minutes";
  if (minutes < 58) return `about ${plural(Math.trunc((minutes + 2) / 5) * 5, "minute")}`;
  const hours = Math.round(ms / (60 * MINUTE_MS));
  if (hours < 48) return `about ${plural(hours, "hour")}`;
  return `about ${plural(Math.round(ms / (24 * 60 * MINUTE_MS)), "day")}`;
}
function windowLength(ms: number): string {
  const minutes = Math.max(1, Math.round(ms / MINUTE_MS));
  if (minutes < 60) return plural(minutes, "minute");
  const hours = Math.trunc(minutes / 60);
  if (hours < 24) return minutes % 60 === 0 ? plural(hours, "hour") : `${plural(hours, "hour")} ${plural(minutes % 60, "minute")}`;
  const days = Math.trunc(hours / 24);
  return hours % 24 === 0 ? plural(days, "day") : `${plural(days, "day")} ${plural(hours % 24, "hour")}`;
}
/** An availability, rounded down to two places (render.go percent). */
const percent = (a: number) => (a >= 1 ? "100%" : `${(Math.floor(a * 10000 + 1e-9) / 100).toFixed(2)}%`);

const OVERRIDE_TITLE = "Our team set this status by hand; it is not a measurement by our monitors.";

function component(c: PreviewComponent, clk: ReturnType<typeof clock>): string {
  const note = c.overridden ? `<span class="note" title="${OVERRIDE_TITLE}">· Set by our team</span>` : "";
  let total = 0;
  let measured = 0;
  const bars = c.days.map((d) => {
    const date = clk.day(new Date(`${d.date}T00:00:00Z`));
    let cls = "none";
    let title = `${date}: no data`;
    if (d.availability !== null) {
      total += d.availability;
      measured++;
      title = `${date}: ${percent(d.availability)} available`;
      cls = d.availability >= 0.999 ? "ok" : d.availability >= 0.99 ? "warn" : "bad";
    }
    if (d.maintenance) title += ", maintenance";
    return `<li class="bar b-${cls}${d.maintenance ? " b-maint" : ""}" title="${esc(title)}"><span class="sr">${esc(title)}</span></li>`;
  });
  const n = c.days.length;
  const summary = measured > 0 ? `${percent(total / measured)} average daily uptime` : "No data";
  const history =
    n > 0
      ? `\n<ol class="bars" aria-label="${esc(c.name)}: daily availability, ${n} days, oldest first">\n${bars.join("\n")}\n</ol>\n<p class="summary"><span>${n === 1 ? "Today" : `${n - 1} days ago`}</span><span class="uptime">${summary}</span><span>Today</span></p>`
      : "";
  return `<li class="component">
<div class="row">
<div><h3>${esc(c.name)}</h3>${c.description ? `<p class="desc">${esc(c.description)}</p>` : ""}</div>
<p class="state s-${c.state}">${ICON[c.state]}<span>${LABEL[c.state]}</span>${note}</p>
</div>${history}
</li>`;
}

function updates(list: readonly PreviewUpdate[], clk: ReturnType<typeof clock>): string {
  return [...list]
    .reverse()
    .map((u) => {
      const paragraphs = u.body
        .replace(/\r\n/g, "\n")
        .split("\n\n")
        .map((p) => p.replace(/^\n+|\n+$/g, ""))
        .filter((p) => p.trim() !== "")
        .map((p) => `<p>${p.split("\n").map(esc).join("<br>")}</p>`)
        .join("");
      return `<li><div class="ustatus"><span class="uword u-${u.status}">${capitalized(u.status.replace(/_/g, " "))}</span><time datetime="${iso(u.at)}">${clk.at(u.at)}</time></div>${paragraphs}</li>`;
    })
    .join("\n");
}

function incident(i: PreviewIncident, clk: ReturnType<typeof clock>): string {
  const when = i.resolvedAt ? `${clk.window(i.startedAt, i.resolvedAt)} (${windowLength(i.resolvedAt.getTime() - i.startedAt.getTime())})` : `Since ${clk.at(i.startedAt)}`;
  return `<article class="notice" id="incident-${esc(i.id)}">
<h3>${esc(i.title)}</h3>
<p class="meta"><span class="i-${i.impact}">${capitalized(i.impact)} impact</span>${i.components.length ? ` · ${esc(i.components.join(", "))}` : ""} · ${when}</p>
<ol class="updates">
${updates(i.updates, clk)}
</ol>
</article>`;
}

function maintenance(m: PreviewMaintenance, clk: ReturnType<typeof clock>, generated: Date): string {
  let when = `${clk.window(m.startsAt, m.endsAt)} (${windowLength(m.endsAt.getTime() - m.startsAt.getTime())})`;
  if (m.status === "scheduled" && m.startsAt > generated) when += ` · starts in ${about(m.startsAt.getTime() - generated.getTime())}`;
  if (m.status === "in_progress" && m.endsAt > generated) when += ` · ends in ${about(m.endsAt.getTime() - generated.getTime())}`;
  return `<article class="notice" id="maintenance-${esc(m.id)}">
<h3>${esc(m.title)}</h3>
<p class="meta"><span class="tone s-maintenance">${ICON.maintenance}${capitalized(m.status.replace(/_/g, " "))}</span>${m.components.length ? ` · ${esc(m.components.join(", "))}` : ""} · ${when}</p>${
    m.updates.length ? `\n<ol class="updates">\n${updates(m.updates, clk)}\n</ol>` : ""
  }
</article>`;
}

/** The banner's second line (render.go detail): what is going on, linked to where the page says more. */
function detail(components: readonly PreviewComponent[], active: readonly PreviewIncident[], inProgress: readonly PreviewMaintenance[]): string {
  const ongoing: { text: string; href?: string }[][] = [];
  if (active.length > 0) ongoing.push([{ text: plural(active.length, "incident"), href: `#incident-${active[0].id}` }]);
  const maint = components.filter((c) => c.state === "maintenance").map((c) => c.name);
  const noData = components.filter((c) => c.state === "no_data").map((c) => c.name);
  const href = inProgress.length > 0 ? `#maintenance-${inProgress[0].id}` : undefined;
  if (maint.length > 0) ongoing.push([{ text: `maintenance on ${maint.join(", ")}`, href }]);
  else if (inProgress.length > 0) ongoing.push([{ text: "maintenance", href }]);
  const out: { text: string; href?: string }[] = [];
  ongoing.forEach((parts, i) => {
    if (i > 0) out.push({ text: " and " });
    out.push(...parts);
  });
  if (out.length > 0) {
    out[0] = { ...out[0], text: capitalized(out[0].text) };
    out.push({ text: " in progress, below." });
  }
  if (noData.length > 0 && noData.length < components.length) {
    if (out.length > 0) out.push({ text: " " });
    out.push({ text: `No current data for ${noData.join(", ")}.` });
  }
  return out.map((p) => (p.href ? `<a href="${esc(p.href)}">${esc(p.text)}</a>` : esc(p.text))).join("");
}

/** The whole index.html, as the publisher would write it for `doc`. */
export function renderPreviewPage(doc: PreviewDocument): string {
  const clk = clock(doc.generatedAt);
  const overall = overallOf(doc.components);
  const active = doc.incidents.filter((i) => !i.resolved);
  const history = doc.incidents.filter((i) => i.resolved);
  const inProgress = doc.maintenance.filter((m) => m.status === "in_progress");
  const scheduled = doc.maintenance.filter((m) => m.status === "scheduled");
  const completed = doc.maintenance.filter((m) => m.status === "completed").reverse();
  const measured = doc.components.filter((c) => c.state === "degraded" || c.state === "outage");
  const maintBars = doc.components.some((c) => c.days.some((d) => d.maintenance));
  const legend: [string, string][] = [
    ["b-ok", "≥ 99.9%"],
    ["b-warn", "≥ 99%"],
    ["b-bad", "< 99%"],
    ["b-none", "No data"],
    ...(maintBars ? ([["b-ok b-maint", "Maintenance"]] as [string, string][]) : []),
  ];
  const generated = `<time datetime="${iso(doc.generatedAt)}">${clk.at(doc.generatedAt)}</time>`;
  const lines = detail(doc.components, active, inProgress);
  const title = esc(doc.title);
  return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="${FORGE_CSP}">
<meta name="referrer" content="no-referrer">
<meta name="color-scheme" content="light dark">
<title>${title}</title>
<meta name="description" content="${title}: the current state of each component, its daily availability, and incidents and maintenance.">
<link rel="alternate" type="application/atom+xml" title="${title}" href="feed.atom">
<link rel="alternate" type="application/json" title="${title} (JSON)" href="status.json">
<style>${FORGE_STYLE}</style>
</head>
<body>
<header class="wrap top">
<h1><span>${title}</span></h1>
</header>
<main class="wrap page">
<section class="banner s-${overall.state}" aria-labelledby="overall-h">
<span class="mark" aria-hidden="true">${ICON[overall.state]}<span class="clock"></span></span>
<div>
<h2 id="overall-h"><span class="known">Last known: </span><span class="said">${overall.message}</span></h2>${lines ? `\n<p class="detail">${lines}</p>` : ""}
<p class="asof">As of ${generated}<span class="again"> · <a href="">Reload</a> for the latest</span></p>
</div>
</section>
<section class="section" aria-labelledby="components-h">
<h2 id="components-h" class="sr">Components</h2>
<ul class="components">
${doc.components.map((c) => component(c, clk)).join("\n")}
</ul>
<ul class="legend" aria-label="Daily bars: availability">
${legend.map(([cls, label]) => `<li><span class="swatch ${cls}" aria-hidden="true"></span>${esc(label)}</li>`).join("\n")}
</ul>
</section>${
    inProgress.length ? `\n<section class="section" aria-labelledby="in-progress-h">\n<h2 id="in-progress-h">Maintenance in progress</h2>${inProgress.map((m) => maintenance(m, clk, doc.generatedAt)).join("")}\n</section>` : ""
  }
<section class="section" aria-labelledby="current-h">
<h2 id="current-h">Current incidents</h2>${active.map((i) => incident(i, clk)).join("")}${measured
    .map(
      (c) =>
        `\n<article class="notice measured">\n<h3>${esc(c.name)}: <span class="tone s-${c.state}">${ICON[c.state]} ${LABEL[c.state].toLowerCase()}</span></h3>\n<p class="meta">${
          c.overridden ? `<span title="${OVERRIDE_TITLE}">Status set by our team</span>` : "Detected automatically by our monitors"
        }</p>\n</article>`
    )
    .join("")}${active.length || measured.length ? "" : `\n<p class="empty">No incidents reported.</p>`}
</section>${
    scheduled.length ? `\n<section class="section" aria-labelledby="scheduled-h">\n<h2 id="scheduled-h">Scheduled maintenance</h2>${scheduled.map((m) => maintenance(m, clk, doc.generatedAt)).join("")}\n</section>` : ""
  }
<section class="section" aria-labelledby="history-h">
<h2 id="history-h">Past incidents</h2>${history.map((i) => incident(i, clk)).join("")}${history.length ? "" : `\n<p class="empty">No recent incidents.</p>`}
</section>${
    completed.length ? `\n<section class="section" aria-labelledby="completed-h">\n<h2 id="completed-h">Recent maintenance</h2>${completed.map((m) => maintenance(m, clk, doc.generatedAt)).join("")}\n</section>` : ""
  }
</main>
<footer class="foot">
<div class="wrap foot-in">
<p><a href="feed.atom">Atom feed</a> · <a href="status.json">status.json</a></p>
<p>Updated ${generated}</p>
</div>
</footer>
</body>
</html>
`;
}

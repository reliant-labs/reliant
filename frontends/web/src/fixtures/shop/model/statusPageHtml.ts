// Copyright (c) 2026 Reliant Labs

/**
 * The shop pack's PreviewStatusPage answer: an index.html in the shape forge's
 * renderer (forge/pkg/statuspage, Render) writes, so the console's preview
 * frame shows what a real one looks like. NOT rendered by forge here: the
 * <head>'s stylesheet and its Content-Security-Policy (which names that
 * stylesheet's sha256, so the page's own policy allows it) are copied
 * byte for byte from one forge render; the body is shop's story written in
 * the renderer's markup. Refresh FORGE_STYLE and FORGE_CSP together from a
 * new render when forge's page changes, or the hash no longer matches.
 */

/** forge's page stylesheet, verbatim (its sha256 is in FORGE_CSP). */
const FORGE_STYLE = ":root{color-scheme:light;--canvas:#f7f7f8;--panel:#ffffff;--line:#e4e4e9;--fg:#18181b;--body:#3f3f46;--muted:#5f5f6b;--ok:#067647;--warn:#a04d00;--bad:#c0262d;--maint:#0b5cc8;--ok-bar:#16a34a;--warn-bar:#c97a00;--bad-bar:#dc2626;--none-bar:#d4d4dc;--line-warn:#e9c46a;--line-bad:#f1a7a7;--line-maint:#9ec1ee;--focus:#0b5cc8}\n@media (prefers-color-scheme:dark){:root{color-scheme:dark;--canvas:#0a0a0f;--panel:#111118;--line:#25262f;--fg:#f4f4f5;--body:#b9b9c1;--muted:#9d9da6;--ok:#34d399;--warn:#fcd34d;--bad:#f87171;--maint:#8ab4f8;--ok-bar:#10b981;--warn-bar:#fbbf24;--bad-bar:#ef4444;--none-bar:#34353f;--line-warn:#6f571d;--line-bad:#6a2529;--line-maint:#344b6e;--focus:#8ab4f8}}\n*{box-sizing:border-box}\nbody{margin:0;background:var(--canvas);color:var(--fg);font:16px/1.5 system-ui,-apple-system,\"Segoe UI\",Roboto,\"Helvetica Neue\",Arial,sans-serif;-webkit-font-smoothing:antialiased;overflow-wrap:break-word}\n.wrap{max-width:48rem;margin:0 auto;padding:0 1.25rem}\n@media (min-width:40rem){.wrap{padding:0 1.5rem}}\na{color:var(--fg);text-decoration-color:var(--muted);text-underline-offset:.2em}\na:hover{text-decoration-color:var(--fg)}\na:focus-visible{outline:2px solid var(--focus);outline-offset:2px;border-radius:2px}\n.top{display:flex;flex-wrap:wrap;align-items:center;justify-content:space-between;gap:.75rem 1.5rem;padding-top:2.5rem;padding-bottom:2rem}\nh1{display:flex;align-items:center;gap:.625rem;margin:0;font-size:1.25rem;font-weight:600;line-height:1.3}\n.logo{display:block;height:1.5rem;width:auto}\n.links{display:flex;flex-wrap:wrap;gap:.25rem 1.25rem;list-style:none;margin:0;padding:0;font-size:.875rem}\n.links a,.foot a{color:var(--muted);text-decoration:none}\n.links a:hover,.foot a:hover{color:var(--fg);text-decoration:underline}\n.page{display:flex;flex-direction:column;gap:2.5rem;padding-bottom:4rem}\nh2{margin:0;font-size:1rem;font-weight:600;line-height:1.5}\nh3{margin:0;font-size:1rem;font-weight:600;text-wrap:balance}\n.section{display:flex;flex-direction:column;gap:.75rem}\n.s-operational{--tone:var(--ok)}.s-degraded{--tone:var(--warn)}.s-outage{--tone:var(--bad)}.s-maintenance{--tone:var(--maint)}.s-no_data{--tone:var(--muted)}\n.icon{flex:none;color:var(--tone)}\n.tone{color:var(--tone)}\n.banner{display:flex;align-items:flex-start;gap:.75rem;background:var(--panel);border:1px solid var(--line);border-radius:.75rem;padding:.25rem 1.25rem 1rem;animation:aged 1ms 120s forwards}\n.banner.s-degraded{border-color:var(--line-warn)}.banner.s-outage{border-color:var(--line-bad)}.banner.s-maintenance{border-color:var(--line-maint)}\n@keyframes aged{to{border-color:var(--line)}}\n.mark{display:grid;flex:none;margin-top:1.40625rem}\n.mark .icon{grid-area:1/1;width:1.125rem;height:1.125rem;animation:gone 1ms 120s forwards}\n.clock{grid-area:1/1;position:relative;width:1.125rem;height:1.125rem;border:2px solid;border-radius:50%;color:var(--muted);visibility:hidden;animation:shown 1ms 120s forwards}\n.clock::before{content:\"\";position:absolute;left:calc(50% - 1px);top:2px;width:2px;height:calc(50% - 2px);background:currentColor}\n.clock::after{content:\"\";position:absolute;left:calc(50% - 1px);top:calc(50% - 1px);width:calc(50% - 2px);height:2px;background:currentColor}\n.banner h2{font-size:1.125rem;line-height:1.5}\n.known{display:block;font-size:.75rem;font-weight:500;line-height:1.5;color:var(--fg);visibility:hidden;animation:shown 1ms 120s forwards}\n.said,.state,.state .icon,.measured .tone,.measured .tone .icon{animation:dim 1ms 120s forwards}\n@keyframes dim{to{color:var(--muted)}}\n.detail{margin:.25rem 0 0;font-size:.875rem;color:var(--body)}\n.detail a{color:var(--body)}\n.asof{margin:.25rem 0 0;font-size:.75rem;color:var(--muted)}\n.asof a{color:var(--body)}\n@keyframes shown{to{visibility:visible}}\n.banner.unavailable{padding:1rem 1.25rem;animation:none}\n.unavailable .mark{margin-top:.28125rem}\n.unavailable .clock{visibility:visible;animation:none}\n.reload{margin:.5rem 0 0;font-size:.875rem;color:var(--fg)}\n@keyframes gone{to{visibility:hidden}}\n.components{list-style:none;margin:0;padding:0;background:var(--panel);border:1px solid var(--line);border-radius:.75rem}\n.component{display:flex;flex-direction:column;gap:.75rem;padding:1rem 1.25rem}\n.component+.component{border-top:1px solid var(--line)}\n.row{display:flex;flex-wrap:wrap;justify-content:space-between;align-items:baseline;gap:.25rem 1rem}\n.row>div{flex:1 1 8rem;min-width:0}\n.row h3{font-weight:500}\n.desc{margin:.125rem 0 0;font-size:.875rem;color:var(--muted)}\n.state{display:flex;flex-wrap:wrap;align-items:center;gap:0 .375rem;margin:0;font-size:.875rem;color:var(--tone)}\n.note{font-size:.75rem;color:var(--muted)}\n.bars{display:flex;gap:2px;list-style:none;margin:0;padding:0;height:2.25rem}\n@media (max-width:40rem){.bars{gap:1px}}\n.bar{flex:1;min-width:1px;border-radius:1.5px}\n.b-ok{background:var(--ok-bar)}\n.b-warn{background:var(--warn-bar);clip-path:polygon(0 0,50% 22%,100% 0,100% 100%,0 100%)}\n.b-bad{background:var(--bad-bar);clip-path:polygon(0 0,50% 45%,100% 0,100% 100%,0 100%)}\n.b-none{background:var(--none-bar)}\n.b-maint{box-shadow:inset 0 -.25rem 0 var(--maint),inset 0 -.375rem 0 var(--panel)}\n.summary{display:flex;justify-content:space-between;gap:.5rem;margin:0;font-size:.75rem;color:var(--muted)}\n.uptime{color:var(--body)}\n.legend{display:flex;flex-wrap:wrap;gap:.25rem 1rem;list-style:none;margin:0;padding:0;font-size:.75rem;color:var(--muted)}\n.legend li{display:flex;align-items:center;gap:.375rem}\n.swatch{display:block;width:.375rem;height:.875rem;border-radius:1.5px}\n.notice{display:flex;flex-direction:column;gap:.25rem;background:var(--panel);border:1px solid var(--line);border-radius:.75rem;padding:1rem 1.25rem}\n.meta{margin:0;font-size:.875rem;color:var(--muted)}\n.meta .icon{vertical-align:-2px;margin-right:.25rem}\n.i-minor{color:var(--warn)}.i-major,.i-critical{color:var(--bad)}.i-critical{font-weight:600}\n.updates{display:flex;flex-direction:column;gap:1rem;list-style:none;margin:.75rem 0 0;padding:0 0 0 1rem;border-left:1px solid var(--line)}\n.ustatus{display:flex;flex-wrap:wrap;align-items:baseline;gap:0 .5rem;font-size:.875rem}\n.uword{font-weight:500}\n.u-investigating{color:var(--bad)}.u-identified{color:var(--warn)}.u-monitoring,.u-in_progress{color:var(--maint)}.u-resolved,.u-completed{color:var(--ok)}.u-scheduled{color:var(--fg)}\n.ustatus time{font-size:.75rem;color:var(--muted)}\n.updates p{margin:.25rem 0 0;font-size:.875rem;color:var(--body)}\n.empty{margin:0;font-size:.875rem;color:var(--muted)}\n.foot{border-top:1px solid var(--line)}\n.foot-in{display:flex;flex-wrap:wrap;justify-content:space-between;gap:.5rem 1.25rem;padding-top:1.5rem;padding-bottom:1.5rem;font-size:.875rem;color:var(--muted)}\n.foot p{margin:0}\n.sr{position:absolute;width:1px;height:1px;overflow:hidden;clip:rect(0 0 0 0);white-space:nowrap}\n:root{--accent:#5b21b6}\nbody{border-top:3px solid var(--accent)}\n@media print{:root{color-scheme:light;--canvas:#f7f7f8;--panel:#ffffff;--line:#e4e4e9;--fg:#18181b;--body:#3f3f46;--muted:#5f5f6b;--ok:#067647;--warn:#a04d00;--bad:#c0262d;--maint:#0b5cc8;--ok-bar:#16a34a;--warn-bar:#c97a00;--bad-bar:#dc2626;--none-bar:#d4d4dc;--line-warn:#e9c46a;--line-bad:#f1a7a7;--line-maint:#9ec1ee;--focus:#0b5cc8;--canvas:#ffffff}.banner{animation:none;border-color:var(--line)}.mark .icon{animation:none;visibility:hidden}.clock,.known{animation:none;visibility:visible}.said,.state,.state .icon,.measured .tone,.measured .tone .icon{animation:none;color:var(--muted)}.again{display:none}.bar,.swatch{-webkit-print-color-adjust:exact;print-color-adjust:exact}.component,.notice{break-inside:avoid}}\n";

/** The page's own policy, verbatim (HTML-escaped, as forge writes it). */
const FORGE_CSP = "default-src &#39;none&#39;; style-src &#39;sha256-M&#43;QlZoRf4mKKccLpT6KKraaIhEebIP2tZxSo7fQgbP0=&#39;; img-src https:; base-uri &#39;none&#39;; form-action &#39;none&#39;";

const ICON = {"operational": "<svg class=\"icon\" width=\"14\" height=\"14\" viewBox=\"0 0 16 16\" aria-hidden=\"true\" focusable=\"false\"><path fill=\"currentColor\" fill-rule=\"evenodd\" d=\"M8 1a7 7 0 1 1 0 14A7 7 0 0 1 8 1ZM4.2 8.3 6.9 11l4.9-4.9-1.2-1.2-3.7 3.7-1.5-1.5Z\"/></svg>", "degraded": "<svg class=\"icon\" width=\"14\" height=\"14\" viewBox=\"0 0 16 16\" aria-hidden=\"true\" focusable=\"false\"><path fill=\"currentColor\" fill-rule=\"evenodd\" d=\"M8 1.2 15.4 14.4H.6ZM7.1 5.6h1.8v4.3H7.1ZM7.1 11h1.8v1.8H7.1Z\"/></svg>", "maintenance": "<svg class=\"icon\" width=\"14\" height=\"14\" viewBox=\"0 0 16 16\" aria-hidden=\"true\" focusable=\"false\"><path fill=\"currentColor\" d=\"M10.6 1.2a4.2 4.2 0 0 0-4.1 5.3L1.7 11.3a2.1 2.1 0 0 0 3 3l4.8-4.8a4.2 4.2 0 0 0 5.3-4.1c0-.5-.1-.9-.2-1.3l-2.5 2.5-2.3-.6-.6-2.3 2.5-2.5c-.4-.1-.8-.2-1.3-.2Z\"/></svg>"};

export type PreviewComponentState = "operational" | "degraded" | "maintenance";

export interface PreviewComponent {
  name: string;
  description?: string;
  state: PreviewComponentState;
  /** Set by a person (an override), not measured. */
  manual?: boolean;
  /** 90 daily availabilities, oldest first ("ok" | "warn"). */
  days: readonly ("ok" | "warn")[];
  uptime: string;
}

export interface PreviewNotice {
  id: string;
  title: string;
  meta: string;
  updates: readonly { status: string; word: string; at: Date; body: string }[];
}

export interface PreviewDocument {
  title: string;
  generatedAt: Date;
  banner: { tone: "operational" | "degraded"; said: string; detail?: string };
  components: readonly PreviewComponent[];
  incidents: readonly PreviewNotice[];
  maintenance: readonly PreviewNotice[];
}

const esc = (text: string) => text.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&#34;");
const utc = (date: Date) =>
  `${date.toLocaleDateString("en-US", { month: "short", day: "numeric", timeZone: "UTC" })}, ${date.toLocaleTimeString("en-US", { hour: "numeric", minute: "2-digit", timeZone: "UTC" })} UTC`;
const time = (date: Date) => `<time datetime="${date.toISOString().replace(/\.\d{3}Z$/, "Z")}">${utc(date)}</time>`;
const LABEL: Record<PreviewComponentState, string> = { operational: "Operational", degraded: "Degraded", maintenance: "Maintenance" };

function component(c: PreviewComponent): string {
  const note = c.manual ? `<span class="note" title="Our team set this status by hand; it is not a measurement by our monitors.">· Set by our team</span>` : "";
  const bars = c.days.map((day, i) => `<li class="bar b-${day}"><span class="sr">Day ${i + 1} of 90</span></li>`).join("\n");
  return `<li class="component">
<div class="row">
<div><h3>${esc(c.name)}</h3>${c.description ? `<p class="desc">${esc(c.description)}</p>` : ""}</div>
<p class="state s-${c.state}">${ICON[c.state]}<span>${LABEL[c.state]}</span>${note}</p>
</div>
<ol class="bars" aria-label="${esc(c.name)}: daily availability, 90 days, oldest first">
${bars}
</ol>
<p class="summary"><span>89 days ago</span><span class="uptime">${esc(c.uptime)} average daily uptime</span><span>Today</span></p>
</li>`;
}

function notice(n: PreviewNotice, kind: "incident" | "maintenance"): string {
  const updates = n.updates
    .map((u) => `<li><div class="ustatus"><span class="uword u-${u.status}">${esc(u.word)}</span>${time(u.at)}</div>${u.body.split(/\n\s*\n/).map((p) => `<p>${esc(p.trim())}</p>`).join("")}</li>`)
    .join("\n");
  return `<article class="notice" id="${kind}-${esc(n.id)}">
<h3>${esc(n.title)}</h3>
<p class="meta">${n.meta}</p>
<ol class="updates">
${updates}
</ol>
</article>`;
}

/** The whole document, as the publisher would write it. */
export function renderPreviewPage(doc: PreviewDocument): string {
  const sections = [
    doc.incidents.length > 0 ? `<section class="section" aria-labelledby="current-h">\n<h2 id="current-h">Current incidents</h2>${doc.incidents.map((n) => notice(n, "incident")).join("\n")}\n</section>` : "",
    doc.maintenance.length > 0 ? `<section class="section" aria-labelledby="scheduled-h">\n<h2 id="scheduled-h">Maintenance</h2>${doc.maintenance.map((n) => notice(n, "maintenance")).join("\n")}\n</section>` : "",
  ].filter(Boolean);
  return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="${FORGE_CSP}">
<meta name="referrer" content="no-referrer">
<meta name="color-scheme" content="light dark">
<title>${esc(doc.title)}</title>
<style>${FORGE_STYLE}</style>
</head>
<body>
<header class="wrap top">
<h1><span>${esc(doc.title)}</span></h1>
</header>
<main class="wrap page">
<section class="banner s-${doc.banner.tone}" aria-labelledby="overall-h">
<span class="mark" aria-hidden="true">${ICON[doc.banner.tone]}<span class="clock"></span></span>
<div>
<h2 id="overall-h"><span class="known">Last known: </span><span class="said">${esc(doc.banner.said)}</span></h2>
${doc.banner.detail ? `<p class="detail">${doc.banner.detail}</p>\n` : ""}<p class="asof">As of ${time(doc.generatedAt)}<span class="again"> · <a href="">Reload</a> for the latest</span></p>
</div>
</section>
<section class="section" aria-labelledby="components-h">
<h2 id="components-h" class="sr">Components</h2>
<ul class="components">
${doc.components.map(component).join("\n")}
</ul>
</section>
${sections.join("\n")}
</main>
<footer class="foot">
<div class="wrap foot-in">
<p><a href="feed.atom">Atom feed</a> · <a href="status.json">status.json</a></p>
<p>Updated ${time(doc.generatedAt)}</p>
</div>
</footer>
</body>
</html>
`;
}

// Part of @reliantlabs/forge-web-runtime — the web twin of forge/pkg.
//
// Crawlers that run a page's JavaScript: no session replay for them.
//
// Googlebot's renderer (and other crawlers built on headless Chrome) runs
// the page with a deterministic Math.random. The RUM SDK draws its session id
// from Math.random, so every page the crawler renders, over days, carries the
// same session id, and a recording of it is one "session" many days long,
// stitched from unrelated visits. A crawler is not a person either, so a
// replay of it shows nobody's experience. initBrowserTelemetry records no
// replay where isCrawlerUserAgent says the page runs in one.
//
// The match is on the user agent's own crawler tokens only. It never keys on
// `navigator.webdriver` or "HeadlessChrome": a browser an app's own tests (or
// forge's scripts/browser-telemetry-smoke.mjs) drive is not a crawler, and
// its replay must still record.

// Tokens a crawler names itself by. `bot` must end a word ("Googlebot/2.1",
// "bingbot/2.0", "AdsBot-Google"), so a device name merely containing it
// ("CUBOT") is not matched by it; CUBOT phones are excluded by name too,
// since their model follows the brand ("CUBOT X30").
const CRAWLER =
  /bot\b|crawl|spider|slurp|mediapartners-google|apis-google|google-inspectiontool|googleother|google-read-aloud|google-pagerenderer|google web preview|feedfetcher|chrome-lighthouse|facebookexternalhit|embedly|bingpreview|yandex|baiduspider|ia_archiver|prerender|phantomjs/i;

const NOT_A_CRAWLER = /cubot/i;

/** Whether `userAgent` names a known crawler or link-preview renderer. */
export function isCrawlerUserAgent(userAgent: string | undefined): boolean {
  if (!userAgent) {
    return false;
  }
  return CRAWLER.test(userAgent) && !NOT_A_CRAWLER.test(userAgent);
}

/** Whether this page runs in a known crawler. Never throws. */
export function runningInCrawler(): boolean {
  try {
    return (
      typeof navigator !== "undefined" &&
      isCrawlerUserAgent(navigator.userAgent)
    );
  } catch {
    return false;
  }
}

// Copyright (c) 2026 Reliant Labs

/**
 * Compose links: an approved post opens on its network's own compose page
 * with its text prefilled; the person presses Post there and pastes the
 * post's URL back (RecordItemPublication). Nothing is posted from Reliant.
 *
 * The network is the channel's compose_network (the server knows it from the
 * channel key). Each URL below is the network's share/compose page:
 *
 *   - LinkedIn: https://www.linkedin.com/feed/?shareActive=true&text=… —
 *     undocumented by LinkedIn, widely used. A post that is only a link uses
 *     https://www.linkedin.com/sharing/share-offsite/?url=…, the page
 *     LinkedIn's Share plugin opens (also not documented as a URL).
 *   - X: https://x.com/intent/tweet?text=… — X's Post web intent,
 *     https://docs.x.com/x-for-websites/post-button/guides/web-intent (fetched
 *     2026-12-09). The documented limit is 280 characters.
 *   - Bluesky: https://bsky.app/intent/compose?text=… — Bluesky's action
 *     intent links, https://docs.bsky.app/docs/advanced-guides/intent-links
 *     (fetched 2026-12-09). The documented limit is 300 graphemes.
 *   - Reddit: https://www.reddit.com/submit?url=…&title=… (a link post) or
 *     ?selftext=true&title=…&text=… (a text post) — the submit form's own
 *     parameters, undocumented by Reddit. The person picks the subreddit there.
 *   - Hacker News: https://news.ycombinator.com/submitlink?u=…&t=… — the URL
 *     HN's own bookmarklet opens, https://news.ycombinator.com/bookmarklet.html
 *     (fetched 2026-12-09). It carries a title and a link only.
 *
 * A post over a network's documented limit opens as it is, with a warning:
 * nothing is ever cut silently. The network's page has the last word.
 */

export type ComposeNetwork = "linkedin" | "x" | "bluesky" | "reddit" | "hacker-news";

export interface ComposePost {
  /** The item's title: Reddit's and Hacker News's title field. */
  title: string;
  /** The item's body: the post text. */
  body: string;
}

export interface ComposeLength {
  count: number;
  limit: number;
  /** What count counts, for the warning ("characters", "graphemes"). */
  unit: string;
}

export interface ComposeTarget {
  network: ComposeNetwork;
  /** The network's name, for "Open in <label>". */
  label: string;
  /** The compose page, prefilled. */
  url: string;
  /** The text the page is prefilled with, for Copy when a page drops it. */
  text: string;
  /** Set where the network documents a limit. */
  length?: ComposeLength;
  /** Why the page may not take the post as it is; empty when it should. */
  warnings: string[];
}

const LABELS: Record<ComposeNetwork, string> = {
  linkedin: "LinkedIn",
  x: "X",
  bluesky: "Bluesky",
  reddit: "Reddit",
  "hacker-news": "Hacker News",
};

/** The hosts a network's post URLs live on (a subdomain counts): the server's composeHosts. */
const HOSTS: Record<ComposeNetwork, string[]> = {
  linkedin: ["linkedin.com"],
  x: ["x.com", "twitter.com"],
  bluesky: ["bsky.app"],
  reddit: ["reddit.com", "redd.it"],
  "hacker-news": ["news.ycombinator.com"],
};

export const X_LIMIT = 280;
export const BLUESKY_LIMIT = 300;
/** X counts every link as this many characters, whatever its length (t.co). */
export const X_LINK_LENGTH = 23;

/**
 * A grapheme's weight in X's count: 1 for Latin, punctuation and common
 * symbols, 2 for everything else (CJK, emoji), per twitter-text's v3 ranges.
 */
function xWeight(grapheme: string): number {
  const cp = grapheme.codePointAt(0) ?? 0;
  const light = cp <= 0x10ff || (cp >= 0x2000 && cp <= 0x200d) || (cp >= 0x2010 && cp <= 0x201f) || (cp >= 0x2032 && cp <= 0x2037);
  return light ? 1 : 2;
}

export function isComposeNetwork(v: string): v is ComposeNetwork {
  return Object.hasOwn(LABELS, v);
}

export function composeLabel(network: ComposeNetwork): string {
  return LABELS[network];
}

const LINK = /https?:\/\/[^\s<>"']+/gi;

/** The links in text, without the sentence punctuation that follows one. */
export function links(text: string): string[] {
  return [...text.matchAll(LINK)].map((m) => m[0].replace(/[.,;:!?)\]]+$/, ""));
}

function segments(text: string): string[] {
  const Segmenter = (Intl as { Segmenter?: typeof Intl.Segmenter }).Segmenter;
  if (!Segmenter) return [...text];
  return [...new Segmenter(undefined, { granularity: "grapheme" }).segment(text)].map((s) => s.segment);
}

/** User-perceived characters (graphemes): what Bluesky counts. */
export function graphemes(text: string): number {
  return segments(text).length;
}

/** X's count, approximately (twitter-text is exact): weighted graphemes, every link X_LINK_LENGTH. */
export function xLength(text: string): number {
  let rest = text;
  let n = 0;
  for (const link of links(text)) {
    rest = rest.replace(link, "");
    n += X_LINK_LENGTH;
  }
  return segments(rest).reduce((sum, g) => sum + xWeight(g), n);
}

const enc = encodeURIComponent;

/** The compose page for a post on network, prefilled; null for a network with none. */
export function composeTarget(network: string, post: ComposePost): ComposeTarget | null {
  if (!isComposeNetwork(network)) return null;
  const text = post.body.trim();
  const title = post.title.trim();
  const onlyLink = /^https?:\/\/\S+$/i.test(text);
  const label = LABELS[network];
  const warnings: string[] = [];
  const over = (length: ComposeLength) => {
    if (length.count > length.limit) {
      warnings.push(`${label} allows ${length.limit} ${length.unit}; this post has about ${length.count}. Shorten it there, or here first, before posting.`);
    }
    return length;
  };
  switch (network) {
    case "linkedin":
      return {
        network,
        label,
        text,
        url: onlyLink ? `https://www.linkedin.com/sharing/share-offsite/?url=${enc(text)}` : `https://www.linkedin.com/feed/?shareActive=true&text=${enc(text)}`,
        warnings,
      };
    case "x": {
      const length = over({ count: xLength(text), limit: X_LIMIT, unit: "characters" });
      return { network, label, text, url: `https://x.com/intent/tweet?text=${enc(text)}`, length, warnings };
    }
    case "bluesky": {
      const length = over({ count: graphemes(text), limit: BLUESKY_LIMIT, unit: "characters" });
      return { network, label, text, url: `https://bsky.app/intent/compose?text=${enc(text)}`, length, warnings };
    }
    case "reddit":
      return {
        network,
        label,
        text,
        url: onlyLink
          ? `https://www.reddit.com/submit?url=${enc(text)}&title=${enc(title)}`
          : `https://www.reddit.com/submit?selftext=true&title=${enc(title)}&text=${enc(text)}`,
        warnings,
      };
    case "hacker-news": {
      const link = links(text)[0];
      if (!link) {
        warnings.push("Hacker News's submit page takes a title and a link, and this post has no link: paste the text into the page yourself.");
        return { network, label, text, url: `https://news.ycombinator.com/submitlink?t=${enc(title)}`, warnings };
      }
      if (!onlyLink) warnings.push("Hacker News takes the title and the first link only; the rest of the text does not go with it.");
      return { network, label, text, url: `https://news.ycombinator.com/submitlink?u=${enc(link)}&t=${enc(title)}`, warnings };
    }
  }
}

/** Whether url is an https link on network's own host: what the server accepts as the post's URL. */
export function isPostUrlFor(network: ComposeNetwork, url: string): boolean {
  let u: URL;
  try {
    u = new URL(url.trim());
  } catch {
    return false;
  }
  if (u.protocol !== "https:" || u.username !== "" || u.password !== "") return false;
  const host = u.hostname.toLowerCase();
  return HOSTS[network].some((h) => host === h || host.endsWith(`.${h}`));
}

/** "linkedin.com", "x.com or twitter.com": where a network's post URLs live, for a hint. */
export function postHosts(network: ComposeNetwork): string {
  return HOSTS[network].join(" or ");
}

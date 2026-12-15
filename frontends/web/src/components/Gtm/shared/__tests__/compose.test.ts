// Copyright (c) 2026 Reliant Labs

/**
 * Compose links: each network's compose page, prefilled and encoded; a post
 * over a documented limit is warned about and opened whole, never cut; and
 * the pasted URL must be on the network's own host.
 */

import { describe, expect, it } from "vitest";

import { BLUESKY_LIMIT, composeTarget, graphemes, isPostUrlFor, links, X_LIMIT, xLength } from "../compose";

const post = { title: "We shipped compose links", body: "Approved posts open on the network, prefilled & ready? Yes: 100%." };
const params = (url: string) => new URL(url).searchParams;

describe("composeTarget", () => {
  it("is null for a network with no compose page", () => {
    expect(composeTarget("", post)).toBeNull();
    expect(composeTarget("youtube", post)).toBeNull();
  });

  it("opens LinkedIn's share box with the text, or the share-offsite page for a lone link", () => {
    const t = composeTarget("linkedin", post)!;
    expect(t.label).toBe("LinkedIn");
    expect(t.url.startsWith("https://www.linkedin.com/feed/?shareActive=true&text=")).toBe(true);
    expect(params(t.url).get("text")).toBe(post.body);
    expect(t.warnings).toEqual([]);

    const link = composeTarget("linkedin", { title: "T", body: "  https://reliantlabs.io/blog/x?a=1&b=2  " })!;
    expect(link.url.startsWith("https://www.linkedin.com/sharing/share-offsite/?url=")).toBe(true);
    expect(params(link.url).get("url")).toBe("https://reliantlabs.io/blog/x?a=1&b=2");
  });

  it("opens X's Post intent, encoding every reserved character", () => {
    const t = composeTarget("x", post)!;
    expect(t.url.startsWith("https://x.com/intent/tweet?text=")).toBe(true);
    expect(t.url).not.toContain("&ready");
    expect(t.url).toContain("%26%20ready%3F");
    expect(params(t.url).get("text")).toBe(post.body);
    expect(t.length).toEqual({ count: post.body.length, limit: X_LIMIT, unit: "characters" });
  });

  it("opens Bluesky's compose intent", () => {
    const t = composeTarget("bluesky", post)!;
    expect(t.url.startsWith("https://bsky.app/intent/compose?text=")).toBe(true);
    expect(params(t.url).get("text")).toBe(post.body);
    expect(t.length?.limit).toBe(BLUESKY_LIMIT);
  });

  it("warns, and never truncates, a post over X's or Bluesky's limit", () => {
    const long = { title: "T", body: "a".repeat(301) };
    for (const network of ["x", "bluesky"]) {
      const t = composeTarget(network, long)!;
      expect(t.warnings).toHaveLength(1);
      expect(t.warnings[0]).toMatch(/allows (280|300) characters; this post has about 301/);
      expect(params(t.url).get("text")).toBe(long.body);
    }
    expect(composeTarget("x", { title: "T", body: "a".repeat(280) })!.warnings).toEqual([]);
    expect(composeTarget("bluesky", { title: "T", body: "a".repeat(281) })!.warnings).toEqual([]);
  });

  it("opens Reddit's submit page as a text post, or a link post for a lone link", () => {
    const t = composeTarget("reddit", post)!;
    const p = params(t.url);
    expect(t.url.startsWith("https://www.reddit.com/submit?selftext=true&")).toBe(true);
    expect(p.get("title")).toBe(post.title);
    expect(p.get("text")).toBe(post.body);

    const link = params(composeTarget("reddit", { title: "Launch", body: "https://reliantlabs.io/launch" })!.url);
    expect(link.get("url")).toBe("https://reliantlabs.io/launch");
    expect(link.get("title")).toBe("Launch");
    expect(link.get("text")).toBeNull();
  });

  it("opens Hacker News's submit page with the title and the first link, and says what does not go", () => {
    const lone = composeTarget("hacker-news", { title: "Show HN: Compose links", body: "https://reliantlabs.io/blog/compose" })!;
    expect(lone.url.startsWith("https://news.ycombinator.com/submitlink?")).toBe(true);
    expect(params(lone.url).get("u")).toBe("https://reliantlabs.io/blog/compose");
    expect(params(lone.url).get("t")).toBe("Show HN: Compose links");
    expect(lone.warnings).toEqual([]);

    const withText = composeTarget("hacker-news", { title: "T", body: "Read it: https://reliantlabs.io/a. Then https://b.example." })!;
    expect(params(withText.url).get("u")).toBe("https://reliantlabs.io/a");
    expect(withText.warnings).toEqual([expect.stringMatching(/title and the first link only/)]);

    const noLink = composeTarget("hacker-news", post)!;
    expect(params(noLink.url).get("u")).toBeNull();
    expect(params(noLink.url).get("t")).toBe(post.title);
    expect(noLink.warnings).toEqual([expect.stringMatching(/no link/)]);
  });
});

describe("counting", () => {
  it("finds links without trailing punctuation", () => {
    expect(links("See https://a.example/x, and (https://b.example/y).")).toEqual(["https://a.example/x", "https://b.example/y"]);
  });

  it("counts graphemes, as Bluesky does", () => {
    expect(graphemes("héllo")).toBe(5);
    expect(graphemes("👨‍👩‍👧‍👦")).toBe(1);
  });

  it("counts as X does: links 23, CJK and emoji 2", () => {
    expect(xLength("hello https://example.com/a/very/long/path/indeed")).toBe(6 + 23);
    expect(xLength("日本")).toBe(4);
    expect(xLength("hi 👨‍👩‍👧‍👦")).toBe(5);
  });
});

describe("isPostUrlFor", () => {
  it.each([
    ["linkedin", "https://www.linkedin.com/feed/update/urn:li:activity:1/", true],
    ["linkedin", "http://www.linkedin.com/feed/update/urn:li:activity:1/", false],
    ["linkedin", "https://linkedin.com.evil.example/p", false],
    ["linkedin", "https://user@linkedin.com/p", false],
    ["x", "https://x.com/me/status/1", true],
    ["x", "https://mobile.twitter.com/me/status/1", true],
    ["x", "https://bsky.app/profile/me/post/1", false],
    ["bluesky", "https://bsky.app/profile/me.bsky.social/post/3k", true],
    ["reddit", "https://old.reddit.com/r/golang/comments/abc/t/", true],
    ["reddit", "https://redd.it/abc", true],
    ["hacker-news", "https://news.ycombinator.com/item?id=1", true],
    ["hacker-news", "https://ycombinator.com/item?id=1", false],
    ["hacker-news", "not a url", false],
  ] as const)("%s %s → %s", (network, url, ok) => {
    expect(isPostUrlFor(network, url)).toBe(ok);
  });
});

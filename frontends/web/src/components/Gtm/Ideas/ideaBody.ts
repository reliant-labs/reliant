// Copyright (c) 2026 Reliant Labs

/**
 * An idea's `body_md` read as the pages show it: its first paragraph is why
 * (the rationale: why this, why now), and the rest is the draft it carries.
 * One field on the wire (GtmIdea.body_md), two cards on the page; editing the
 * draft writes the two back together, so the rationale is never lost.
 */

export interface IdeaBody {
  why: string;
  draft: string;
}

export function splitIdeaBody(bodyMd: string): IdeaBody {
  const gap = /\r?\n[^\S\r\n]*\r?\n/.exec(bodyMd);
  // With no draft payload, keep trailing blank lines in the rationale.
  if (!gap || gap.index + gap[0].length === bodyMd.length) return { why: bodyMd, draft: "" };
  return { why: bodyMd.slice(0, gap.index), draft: bodyMd.slice(gap.index + gap[0].length) };
}

export function joinIdeaBody({ why, draft }: IdeaBody): string {
  return draft ? `${why}\n\n${draft}` : why;
}

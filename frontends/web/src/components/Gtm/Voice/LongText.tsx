// Copyright (c) 2026 Reliant Labs

/** Text a person wrote, as written. A long one is cut to its first lines until asked for whole. */

import { useState } from "react";

import Button from "@/components/forge-ui/button";

const LONG_CHARS = 1200;
const LONG_LINES = 14;

export function LongText({ text, label }: { text: string; label: string }) {
  const [all, setAll] = useState(false);
  const long = text.length > LONG_CHARS || text.split("\n").length > LONG_LINES;
  return (
    <div className="max-w-prose">
      <p className={`whitespace-pre-wrap break-words text-ui text-ink ${long && !all ? "line-clamp-[12]" : ""}`}>{text}</p>
      {long && (
        <Button variant="ghost" size="xs" className="mt-1" aria-expanded={all} aria-label={`${all ? "Show less" : "Show all"}: ${label}`} onClick={() => setAll(!all)}>
          {all ? "Show less" : "Show all"}
        </Button>
      )}
    </div>
  );
}

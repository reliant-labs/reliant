// Copyright (c) 2026 Reliant Labs

import { useLayoutEffect, useRef } from "react";

/**
 * Opens a dialog at the top of its content: put the ref on the content's
 * root. A Modal focuses its first control on open, and the browser scrolls to
 * it, which on a phone hides everything above, here the part that says what a
 * deletion does. Call it in the component that renders the Modal: its layout
 * effect runs after the Modal's, so after the focus. Focus itself stays put.
 */
export function useOpenAtTop(open: boolean) {
  const ref = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    if (open) ref.current?.scrollIntoView?.({ block: "start" });
  }, [open]);
  return ref;
}

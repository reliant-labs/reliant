import type { ChatState } from "@reliantlabs/sdk/client";

import { transcriptRows } from "../src/lib/transcript-rows";

/** The transcript's work folds by row id, and the reports folded into them. */
export function transcriptWork(state: ChatState, ownerDetails = false) {
  const rows = transcriptRows(state, { ownerDetails });
  const byRow = new Map(rows.flatMap((row) => (row.work ? [[row.id, row.work] as const] : [])));
  return {
    rows,
    byRow,
    foldedReports: new Set(
      [...byRow.values()].flatMap((work) => (work.reports ?? []).map(({ id }) => id)),
    ),
  };
}

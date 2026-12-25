// Copyright (c) 2026 Reliant Labs

/**
 * An admin action run from a data-browser row: the action's form in a dialog,
 * prefilled from the row (`from_row`), its hidden fields left out of the form
 * and listed as what the row gives, then the same confirmation and result as
 * on the action's own page (AdminActionForm).
 *
 * The row the grid holds is only the columns on screen. When the action fills
 * a field from a column that is not among them, the dialog reads the whole
 * row by its primary key first (one more audited read, like opening the row's
 * page), so a hidden field is never sent blank or typed in by hand. A table
 * without a key has no such read: the field is shown for the operator to fill.
 */

import { useMemo, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";

import Modal from "@/components/forge-ui/modal";
import { adminActionsServiceKeys } from "@/hooks/controlplane/admin-actions-service-hooks_gen";
import type { AdminActionView } from "@/services/controlPlane/adminActions/adminActionsApi";
import type { BrowseInput, DataAccessConfirmation, DbCell, DbTable } from "@/services/controlPlane/observability/appDatabaseApi";

import { qualifiedName, rowFilters, rowLabel, rowRecord, rowValuesOf } from "../Data/dataLinks-model";
import { DataError, DataLoading } from "../Data/DataStates";
import { useBrowseTable } from "../Data/useDataBrowser";
import { AdminActionForm, type AdminActionOutcome } from "./AdminActionPanel";
import { missingRowColumns, rowObject } from "./rowActionsModel";

export interface RowActionTarget {
  action: AdminActionView;
  /** The row as the grid (or the row page) read it. */
  record: ReadonlyMap<string, DbCell>;
  truncatedColumns?: readonly string[];
  /** The row's `row` param (its primary key), null for a table without one. */
  rowParam: string | null;
}

export function RowActionDialog({
  env,
  database,
  table,
  target,
  releaseId,
  access,
  onClose,
}: {
  env: { id: string; name: string };
  database: string;
  table: DbTable;
  target: RowActionTarget;
  releaseId: string;
  access?: DataAccessConfirmation;
  onClose: () => void;
}) {
  const { action, record, rowParam } = target;
  const name = qualifiedName(table);
  const values = rowParam ? rowValuesOf(table, rowParam) : null;
  const shown = useMemo(() => rowObject(record, target.truncatedColumns), [record, target.truncatedColumns]);
  const needsWholeRow = missingRowColumns(action, shown).length > 0 && !!values;
  const request: BrowseInput | null = useMemo(
    () =>
      needsWholeRow && values
        ? { environmentId: env.id, database, table: name, columns: [], filters: rowFilters(table, values), sort: [], limit: 1, offset: 0, count: "none", ...(access ? { access } : {}) }
        : null,
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `values` is derived from rowParam
    [needsWholeRow, env.id, database, name, table, rowParam, access]
  );
  const whole = useBrowseTable(request);
  const wholeRow = whole.data?.rows[0];
  const row = useMemo(() => (wholeRow && whole.data ? rowObject(rowRecord(whole.data.columns, wholeRow), whole.data.columns.filter((_, i) => whole.data!.truncatedCells[0]?.includes(i)).map((column) => column.name)) : shown), [wholeRow, whole.data, shown]);
  const [outcome, setOutcome] = useState<AdminActionOutcome>(null);
  const queryClient = useQueryClient();
  const where = values ? `${name} · ${rowLabel(table, values)}` : name;

  return (
    <Modal
      open
      onClose={onClose}
      size="lg"
      title={action.label}
      description={
        <>
          On <span className="font-mono">{where}</span> in {env.name}
        </>
      }
    >
      <div data-testid="row-action-dialog">
        {needsWholeRow && !wholeRow ? (
          whole.error ? (
            <DataError error={whole.error} env={env.name} subject={name} onRetry={() => void whole.refetch()} retrying={whole.isFetching} testId="row-action-row-error" />
          ) : whole.data ? (
            <p className="text-ui text-ink-muted" data-testid="row-action-row-gone">
              The row is no longer in {name}: it may have been deleted since the page was read.
            </p>
          ) : (
            <DataLoading rows={3} testId="row-action-row-loading" label="Reading the whole row" />
          )
        ) : missingRowColumns(action, row).length > 0 ? (
          <p data-testid="row-action-incomplete">This action cannot run: required row columns are missing, empty or truncated: {missingRowColumns(action, row).join(", ")}.</p>
        ) : (
          <AdminActionForm
            key={`${releaseId}/${action.schemaDigest}`}
            env={env}
            action={action}
            releaseId={releaseId}
            row={row}
            embedded
            outcome={outcome}
            onOutcome={(next) => {
              setOutcome(next);
              if (next?.kind === "failure" && next.failure.refetch) void queryClient.invalidateQueries({ queryKey: adminActionsServiceKeys.all });
            }}
          />
        )}
      </div>
    </Modal>
  );
}

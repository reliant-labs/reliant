// Copyright (c) 2026 Reliant Labs

/**
 * What can be done with a declared flag nobody has created yet, from a list.
 * Each action creates it first (CreateChange: off, so nobody's version moves),
 * then:
 *   - "Turn on" (an on/off flag) rolls "on" out to everyone, asking once
 *     first where the environment needs approval (TurnOnConfirm);
 *   - "Set up" goes to the flag's page.
 *
 * A flag someone else created in the meantime is never turned on for them: the
 * list is read again and says so.
 */

import { useState } from "react";
import { useNavigate } from "@tanstack/react-router";
import { useQueryClient } from "@tanstack/react-query";

import AlertBanner from "@/components/forge-ui/alert_banner";
import { NO_REFETCH, refreshFlagLists, rememberChange, useChangeWrites } from "@/hooks/changes-queries";
import { createChangeRequest, rollOutChangeRequest } from "@/services/controlPlane/changes/changesRequests";
import { changeFrom } from "@/services/controlPlane/changes/changesWire";
import { changeErrorKind, describeChangeError } from "@/services/controlPlane/changes/errors";

import { onVariantOf } from "./changeModel";
import type { DeclaredFlag } from "./declaredFlags";
import { TurnOnConfirm } from "./TurnOnConfirm";

export const declaredRowId = (flag: DeclaredFlag) => `${flag.environmentId}/${flag.key}`;

export function useDeclaredFlagActions({
  hrefOf,
  envNameOf,
}: {
  /** The flag's page. `search` goes in with the page's own: a console href already carries a query. */
  hrefOf: (flag: DeclaredFlag, changeId: string, search: { who?: "everyone" | "some" }) => string;
  envNameOf: (environmentId: string) => string;
}) {
  const writes = useChangeWrites();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const [busy, setBusy] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [confirming, setConfirming] = useState<DeclaredFlag | null>(null);

  /** Create the flag, off. Null when it could not be, with the reason shown. */
  const create = async (flag: DeclaredFlag) => {
    setError(null);
    try {
      const request = createChangeRequest({ environmentId: flag.environmentId, key: flag.key, description: flag.declaration.description.slice(0, 2000), unit: "user" });
      const { change } = await writes.createChange(request, NO_REFETCH);
      rememberChange(queryClient, change);
      return changeFrom(change);
    } catch (err) {
      const exists = changeErrorKind(err) === "exists";
      if (exists) refreshFlagLists(queryClient);
      setError(exists ? `Someone just created ${flag.key} in ${envNameOf(flag.environmentId)}. Check it in the list before turning it on.` : describeChangeError(err));
      return null;
    }
  };

  const open = async (flag: DeclaredFlag, who?: "some") => {
    setBusy(declaredRowId(flag));
    const change = await create(flag);
    setBusy(null);
    if (change) void navigate({ href: hrefOf(flag, change.id, { who }) });
  };

  const rollOut = async (flag: DeclaredFlag) => {
    setBusy(declaredRowId(flag));
    const change = await create(flag);
    if (change?.approvalRequired && !flag.approvalRequired) {
      // It came to need approval after the list was read, so nothing has asked: the flag's page does.
      void navigate({ href: hrefOf(flag, change.id, { who: "everyone" }) });
    } else if (change) {
      try {
        const request = rollOutChangeRequest(change.id, { expectedRevision: change.revision, variant: onVariantOf(flag.declaration), everyone: true, percentBp: 0 });
        const reply = await writes.rollOutChange(request, NO_REFETCH);
        rememberChange(queryClient, reply.change);
      } catch (err) {
        // The flag's page holds the approval-code flow.
        if (changeErrorKind(err) === "approval-required") void navigate({ href: hrefOf(flag, change.id, { who: "everyone" }) });
        else setError(`${flag.key} is still off in ${envNameOf(flag.environmentId)}. ${describeChangeError(err)}`);
      }
    }
    setBusy(null);
  };

  const ui = (
    <>
      {error && <AlertBanner variant="error" title="That didn't go through" message={error} dismissible onDismiss={() => setError(null)} data-testid="declared-flag-error" />}
      <TurnOnConfirm
        open={!!confirming}
        flagKey={confirming?.key ?? ""}
        envName={confirming ? envNameOf(confirming.environmentId) : ""}
        confirmLabel="Turn on for everyone"
        onCancel={() => setConfirming(null)}
        onPercentage={() => {
          const flag = confirming;
          setConfirming(null);
          if (flag) void open(flag, "some");
        }}
        onConfirm={() => {
          const flag = confirming;
          setConfirming(null);
          if (flag) void rollOut(flag);
        }}
      />
    </>
  );

  return {
    busy,
    open: (flag: DeclaredFlag) => void open(flag),
    turnOn: (flag: DeclaredFlag) => (flag.approvalRequired ? setConfirming(flag) : void rollOut(flag)),
    ui,
  };
}

export type DeclaredFlagActions = ReturnType<typeof useDeclaredFlagActions>;

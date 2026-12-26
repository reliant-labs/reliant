// Copyright (c) 2026 Reliant Labs

/**
 * One second look before a flag goes on for everyone in an environment that
 * needs a person's approval (prod). There a console session IS that approval,
 * so without this a single click would be both the request and the approval.
 * It names the flag, the environment and who gets it: "everyone", with a
 * percentage offered instead, or for a percentage of 100, 100% of those the
 * run can include (an audience may limit them).
 */

import Button from "@/components/forge-ui/button";
import Modal from "@/components/forge-ui/modal";
import type { ChangeAudience, ChangeUnit } from "@/services/controlPlane/changes/changesTypes";

import { UNIT_LABELS } from "./changeModel";

export interface TurnOnConfirmProps {
  open: boolean;
  flagKey: string;
  envName: string;
  /** What confirming does, as the button that asked says it. */
  confirmLabel: string;
  /** The version everyone gets, for a flag that is not a plain on/off. */
  version?: string;
  /** Set for a percentage of 100: whom it is 100% of. Absent: everyone. */
  among?: { unit: ChangeUnit; audience: ChangeAudience | null };
  onConfirm: () => void;
  /** Offers a percentage instead; absent when a percentage is what asked. */
  onPercentage?: () => void;
  onCancel: () => void;
}

export function TurnOnConfirm({ open, flagKey, envName, confirmLabel, version, among, onConfirm, onPercentage, onCancel }: TurnOnConfirmProps) {
  return (
    <Modal
      open={open}
      onClose={onCancel}
      size="md"
      title={`${confirmLabel} in ${envName}?`}
      footer={
        // Wraps: the modal's footer is one row, and these three do not fit it on a phone.
        <div className="flex w-full flex-wrap justify-end gap-3">
          <Button variant="ghost" onClick={onCancel}>
            Cancel
          </Button>
          {onPercentage && (
            <Button variant="outline" onClick={onPercentage}>
              Start with a percentage
            </Button>
          )}
          <Button variant="primary" onClick={onConfirm} data-testid="turn-on-confirm">
            {confirmLabel}
          </Button>
        </div>
      }
    >
      <p className="text-ui text-ink">
        {among ? `100% of ${among.audience ? "the " : ""}${UNIT_LABELS[among.unit].label.toLowerCase()} in ` : "Everyone in "}
        <span className="font-medium">{envName}</span>
        {among?.audience && ` who can be included (where ${among.audience.attribute} is one of ${among.audience.in.join(", ")})`}
        {among ? " get " : " gets "}
        {version && (
          <>
            the <code className="font-mono">{version}</code> version of{" "}
          </>
        )}
        <code className="font-mono">{flagKey}</code>.
      </p>
    </Modal>
  );
}

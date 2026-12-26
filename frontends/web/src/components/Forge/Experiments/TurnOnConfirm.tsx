// Copyright (c) 2026 Reliant Labs

/**
 * One second look before a flag goes on for everyone in an environment that
 * needs a person's approval (prod). There a console session IS that approval,
 * so without this a single click would be both the request and the approval.
 * It names the flag, the environment and "everyone", and offers a percentage
 * instead.
 */

import Button from "@/components/forge-ui/button";
import Modal from "@/components/forge-ui/modal";

export interface TurnOnConfirmProps {
  open: boolean;
  flagKey: string;
  envName: string;
  /** What confirming does: "Turn on for everyone", or "Give everyone <version>". */
  confirmLabel: string;
  onConfirm: () => void;
  onPercentage: () => void;
  onCancel: () => void;
}

export function TurnOnConfirm({ open, flagKey, envName, confirmLabel, onConfirm, onPercentage, onCancel }: TurnOnConfirmProps) {
  return (
    <Modal
      open={open}
      onClose={onCancel}
      size="sm"
      title={`${confirmLabel} in ${envName}?`}
      footer={
        <>
          <Button variant="ghost" onClick={onCancel}>
            Cancel
          </Button>
          <Button variant="outline" onClick={onPercentage}>
            Start with a percentage
          </Button>
          <Button variant="primary" onClick={onConfirm} data-testid="turn-on-confirm">
            {confirmLabel}
          </Button>
        </>
      }
    >
      <p className="text-ui text-ink">
        Everyone in <span className="font-medium">{envName}</span> gets <code className="font-mono">{flagKey}</code>.
      </p>
    </Modal>
  );
}

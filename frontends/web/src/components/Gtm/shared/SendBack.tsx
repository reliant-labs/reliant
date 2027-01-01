// Copyright (c) 2026 Reliant Labs

/**
 * Sending an item in review back to draft, with the person's reason
 * (UpdateItem status DRAFT, feedback_reason). On an item an agent wrote the
 * service keeps the reason, and later drafting briefs of its campaign (of any
 * item, when it has none) carry it, so the next drafts follow it.
 *
 * Nothing rewrites the item by itself: "Send back and ask for a rewrite"
 * sends it back, then opens a chat with the ask waiting, unsent
 * (rewriteItemPrompt).
 *
 * The dialog closes when the item leaves review, not when the write is sent:
 * a write that fails keeps what the person typed.
 */

import { Sparkles, Undo2 } from "lucide-react";
import { useContext, useState } from "react";

import Button from "@/components/forge-ui/button";
import Modal from "@/components/forge-ui/modal";
import Textarea from "@/components/forge-ui/textarea";
import { GtmItemStatus, type GtmItem } from "@/gen/reliant/v1/gtm_pb";
import { useUpdateItem } from "@/hooks/gtm-service-hooks_gen";
import { toast } from "@/lib/toast-manager";

import { rewriteItemPrompt } from "./askAgent";
import { useAskAgent } from "./AskAgentButton";
import { useGtmOrgId } from "./GtmShell";
import { ItemSavedContext } from "./itemSaved";
import { canSendBack } from "./lifecycle";
import { useGtmWriteError } from "./writes";

/** What a drafting brief carries of a reason (maxOutcomeReasonLen, internal/gtm/outcomes.go): anything longer the writer would never read. */
export const SEND_BACK_REASON_MAX = 300;

export const SENT_BACK = "Sent back to draft";
export const REWRITE_CHAT_OPENED = "Sent back. Send the prompt in this chat to get the rewrite";

export function SendBack({ item }: { item: GtmItem }) {
  const orgId = useGtmOrgId();
  const onSaved = useContext(ItemSavedContext);
  const onError = useGtmWriteError();
  const update = useUpdateItem({ onSuccess: (res) => onSaved(res.item), onError });
  const { ask, starting, dialog } = useAskAgent({ slug: "rewrite", title: "Ask for a rewrite", startedToast: REWRITE_CHAT_OPENED, preferWorkspace: false });
  const [open, setOpen] = useState(false);
  const [reason, setReason] = useState("");
  const [rewriting, setRewriting] = useState(false);
  const why = reason.trim();
  const busy = update.isPending || starting;

  const sendBack = (rewrite: boolean) => {
    setRewriting(rewrite);
    update.mutate(
      { orgId, id: item.id, expectedRevision: item.revision, status: GtmItemStatus.DRAFT, feedbackReason: why || undefined },
      {
        onSuccess: () => {
          setOpen(false);
          setReason("");
          if (rewrite) void ask(rewriteItemPrompt({ id: item.id, title: item.title, reason: why }));
          else toast.success(SENT_BACK);
        },
      },
    );
  };

  return (
    <>
      {canSendBack(item) && (
        <Button variant="outline" size="sm" leftIcon={<Undo2 />} onClick={() => setOpen(true)} aria-haspopup="dialog" aria-label={`Send back to draft: ${item.title}`}>
          Send back to draft
        </Button>
      )}
      <Modal
        open={open && canSendBack(item)}
        onClose={() => setOpen(false)}
        size="md"
        sheetOnMobile
        title="Send this back to draft"
        description={item.title}
        footer={
          <div className="flex w-full flex-wrap justify-end gap-2">
            <Button variant="secondary" size="sm" onClick={() => setOpen(false)} disabled={busy}>
              Cancel
            </Button>
            <Button variant="secondary" size="sm" leftIcon={<Sparkles />} onClick={() => sendBack(true)} loading={busy && rewriting} disabled={!why || busy}>
              Send back and ask for a rewrite
            </Button>
            <Button variant="primary" size="sm" onClick={() => sendBack(false)} loading={busy && !rewriting} disabled={busy}>
              Send back
            </Button>
          </div>
        }
      >
        <div className="space-y-2 text-sm text-ink" data-testid="gtm-send-back">
          <label className="block space-y-1.5">
            <span className="font-medium">What should change?</span>
            <Textarea
              value={reason}
              onChange={(e) => setReason(e.target.value)}
              rows={3}
              maxLength={SEND_BACK_REASON_MAX}
              placeholder="Too formal. Open with the customer's problem, not our product."
              aria-describedby="gtm-send-back-help"
            />
          </label>
          <p id="gtm-send-back-help" className="text-ink-muted">
            If an agent wrote this, its next drafts{item.campaignId ? " for this campaign" : ""} will take your reason into account. This one stays as it is until you edit it or ask for a rewrite.
          </p>
        </div>
      </Modal>
      {dialog}
    </>
  );
}

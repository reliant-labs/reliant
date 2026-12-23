// Copyright (c) 2026 Reliant Labs

import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { MailCheck } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Input from "@/components/forge-ui/input";
import { ConfirmationAddressStatus } from "@/gen/controlplane/services/user/v1/user_pb";
import {
  useBeginConfirmationAddressChange,
  useCancelConfirmationAddressChange,
  useCompleteConfirmationAddressChange,
  useGetConfirmationAddress,
  userServiceKeys,
} from "@/hooks/controlplane/user-service-hooks_gen";
import { hasErrorReason } from "@/lib/errorReasons";

const SUPPORT = "support@reliantlabs.io";

interface Sent {
  fromSentTo: string;
  toSentTo: string;
  oneCode: boolean;
}

/**
 * Where the account's one-time security codes go: the codes that confirm a
 * change to a protected environment's secrets, a database restore, deleting
 * an app, or approving a change. It is kept apart from the sign-in address.
 *
 * Setting it takes two codes: one sent to the address on record and one to
 * the new address (one, when they are the same). Every value shown is masked
 * by the server; this component never sees a whole address it did not type.
 */
export function ConfirmationAddressSection({ signInEmail }: { signInEmail?: string }) {
  const queryClient = useQueryClient();
  const address = useGetConfirmationAddress({});
  const begin = useBeginConfirmationAddressChange();
  const complete = useCompleteConfirmationAddressChange();
  const cancel = useCancelConfirmationAddressChange();

  const [editing, setEditing] = useState(false);
  const [newAddress, setNewAddress] = useState("");
  const [sent, setSent] = useState<Sent | null>(null);
  const [fromCode, setFromCode] = useState("");
  const [toCode, setToCode] = useState("");
  const [error, setError] = useState<string | null>(null);

  const refresh = () => queryClient.invalidateQueries({ queryKey: userServiceKeys.getConfirmationAddress.all });
  const reset = () => {
    setEditing(false);
    setSent(null);
    setNewAddress("");
    setFromCode("");
    setToCode("");
  };

  const ask = (to: string) => {
    setError(null);
    begin.mutate(
      { newAddress: to },
      {
        onSuccess: (res) => {
          setSent({ fromSentTo: res.fromSentTo, toSentTo: res.toSentTo, oneCode: res.oneCode });
          void refresh();
        },
        onError: (err) => setError(messageOf(err)),
      },
    );
  };

  const confirm = () => {
    setError(null);
    complete.mutate(
      { fromCode, toCode: sent?.oneCode ? "" : toCode },
      {
        onSuccess: () => {
          reset();
          void refresh();
        },
        onError: (err) => setError(messageOf(err)),
      },
    );
  };

  const withdraw = () => {
    setError(null);
    cancel.mutate(
      {},
      {
        onSuccess: () => {
          reset();
          void refresh();
        },
        onError: (err) => setError(messageOf(err)),
      },
    );
  };

  if (address.isLoading) {
    return <Shell>Loading…</Shell>;
  }
  if (address.error || !address.data) {
    return <Shell>Your security code address could not be loaded. Reload to try again.</Shell>;
  }
  const a = address.data;
  const pending = a.pendingTo !== "" && !sent;

  let summary: React.ReactNode;
  switch (a.status) {
    case ConfirmationAddressStatus.SET:
      summary = (
        <>
          Codes are sent to <strong>{a.address}</strong>.
        </>
      );
      break;
    case ConfirmationAddressStatus.UNCONFIRMED:
      summary = (
        <>
          Not confirmed yet. Codes are sent to your sign-in address, <strong>{a.confirmFrom}</strong>. Confirm it, or
          choose another address.
        </>
      );
      break;
    case ConfirmationAddressStatus.NEEDS_CONFIRMATION:
      summary = (
        <>
          Confirm an address to keep receiving security codes. A code will be sent to <strong>{a.confirmFrom}</strong>{" "}
          and another to the address you choose.
        </>
      );
      break;
    default:
      summary = (
        <>
          Security codes cannot be sent to this account. Contact{" "}
          <a className="underline" href={`mailto:${SUPPORT}?subject=${encodeURIComponent("Security code address")}`}>
            {SUPPORT}
          </a>{" "}
          to recover it.
        </>
      );
  }
  const canChange = a.status !== ConfirmationAddressStatus.UNAVAILABLE;

  return (
    <Shell>
      <p data-testid="confirmation-address-summary">{summary}</p>

      {error && (
        <div role="alert" className="rounded-lg border border-destructive/20 bg-destructive/10 p-3">
          <p className="text-sm text-destructive-ink">{error}</p>
        </div>
      )}

      {pending && (
        <div className="space-y-2">
          <p>
            A request to use <strong>{a.pendingTo}</strong> is waiting for its codes.
          </p>
          <Button variant="secondary" size="sm" onClick={withdraw} disabled={cancel.isPending}>
            Cancel request
          </Button>
        </div>
      )}

      {sent ? (
        <div className="space-y-3">
          <p>
            {sent.oneCode ? (
              <>
                Enter the code sent to <strong>{sent.fromSentTo}</strong>.
              </>
            ) : (
              <>
                Enter the code sent to <strong>{sent.fromSentTo}</strong> and the code sent to{" "}
                <strong>{sent.toSentTo}</strong>. Codes work for 10 minutes.
              </>
            )}
          </p>
          <Input
            aria-label={`Code sent to ${sent.fromSentTo}`}
            placeholder="Code"
            autoComplete="one-time-code"
            value={fromCode}
            onChange={(e) => setFromCode(e.target.value)}
          />
          {!sent.oneCode && (
            <Input
              aria-label={`Code sent to ${sent.toSentTo}`}
              placeholder="Code"
              autoComplete="one-time-code"
              value={toCode}
              onChange={(e) => setToCode(e.target.value)}
            />
          )}
          <div className="flex gap-2">
            <Button size="sm" onClick={confirm} disabled={complete.isPending || !fromCode || (!sent.oneCode && !toCode)}>
              Confirm
            </Button>
            <Button variant="secondary" size="sm" onClick={withdraw} disabled={cancel.isPending}>
              Cancel
            </Button>
          </div>
        </div>
      ) : editing ? (
        <div className="space-y-3">
          <Input
            aria-label="New security code address"
            type="email"
            placeholder="you@example.com"
            value={newAddress}
            onChange={(e) => setNewAddress(e.target.value)}
          />
          <div className="flex gap-2">
            <Button size="sm" onClick={() => ask(newAddress.trim())} disabled={begin.isPending || !newAddress.trim()}>
              Send codes
            </Button>
            <Button variant="secondary" size="sm" onClick={reset}>
              Cancel
            </Button>
          </div>
        </div>
      ) : (
        canChange && (
          <div className="flex gap-2">
            {a.status === ConfirmationAddressStatus.UNCONFIRMED && signInEmail && (
              <Button size="sm" onClick={() => ask(signInEmail)} disabled={begin.isPending}>
                Confirm this address
              </Button>
            )}
            <Button variant="secondary" size="sm" onClick={() => setEditing(true)}>
              {a.status === ConfirmationAddressStatus.SET ? "Change" : "Use another address"}
            </Button>
          </div>
        )
      )}
    </Shell>
  );
}

function Shell({ children }: { children: React.ReactNode }) {
  return (
    <div className="rounded-lg border border-border bg-card p-6 space-y-4">
      <div className="flex items-start gap-3">
        <div className="p-2 rounded-lg border border-border/60 bg-background">
          <MailCheck className="w-5 h-5 text-muted-foreground" />
        </div>
        <div className="space-y-1">
          <h3 className="text-sm font-semibold">Security code address</h3>
          <p className="text-xs text-muted-foreground">
            One-time codes that confirm changes to protected secrets, database restores, app deletion and change
            approvals are sent here.
          </p>
        </div>
      </div>
      <div className="space-y-3 text-sm">{children}</div>
    </div>
  );
}

function messageOf(err: unknown): string {
  if (hasErrorReason(err, "confirmation_code_invalid")) {
    return "A code is not valid: it is wrong, expired or already used. Start again to get new codes.";
  }
  if (hasErrorReason(err, "confirmation_address_no_anchor")) {
    return `This address cannot be set from here. Contact ${SUPPORT} to recover it.`;
  }
  if (hasErrorReason(err, "confirmation_address_person_only")) {
    return "Sign in to the Reliant web app to change this.";
  }
  return err instanceof Error ? err.message : "Something went wrong. Try again.";
}

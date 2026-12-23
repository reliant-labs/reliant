// Copyright (c) 2026 Reliant Labs

import { useEffect, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { MailCheck } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Input from "@/components/forge-ui/input";
import {
  ConfirmationAddressStatus,
  type GetConfirmationAddressResponse,
} from "@/gen/controlplane/services/user/v1/user_pb";
import {
  useBeginConfirmationAddressChange,
  useCancelConfirmationAddressChange,
  useCompleteConfirmationAddressChange,
  useGetConfirmationAddress,
  userServiceKeys,
} from "@/hooks/controlplane/user-service-hooks_gen";
import { hasErrorReason } from "@/lib/errorReasons";

const SUPPORT = "support@reliantlabs.io";

/** What the last request's codes were sent to, from BeginConfirmationAddressChange. */
interface Sent {
  fromSentTo: string;
  toSentTo: string;
  oneCode: boolean;
  expiresAt?: Date;
  /**
   * When a read this tab started after the send came back (Date.now()), or
   * null until then: only a later read can say the request ended elsewhere.
   */
  verifiedAt: number | null;
}

/** A message, and whether it is an error or a confirmation. */
interface Notice {
  tone: "error" | "info";
  text: string;
}

/**
 * The account's security code address: an address the person saves and
 * verifies for the one-time codes that confirm changes to protected secrets,
 * database restores, app deletion and change approvals.
 *
 * WHERE CODES GO TODAY. Saving an address does not change where codes are
 * sent: they go to the sign-in address. The section says so in every state,
 * and never says a code goes to the saved address.
 *
 * Saving one takes two codes: one sent to the address on record (the saved
 * address, or the sign-in address while none is saved) and one to the new
 * address; one code when they are the same. An open request survives a
 * reload: its codes can be entered from the server's own state, and the two
 * inputs are told apart as "current" and "new", since the masks of two
 * addresses are often the same.
 *
 * Every address the server shows is masked. A deployment where the feature is
 * off answers confirmation_address_not_available, and the section is not
 * shown.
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
  const [notice, setNotice] = useState<Notice | null>(null);
  const [expired, setExpired] = useState(false);
  // The expiry of a server-held request the person has moved on from: until
  // the next read stops showing it, it is not shown as open.
  const [dismissed, setDismissed] = useState<number | null>(null);

  // A different account in this tab: nothing of the last one's request stays.
  useEffect(() => {
    setEditing(false);
    setSent(null);
    setNewAddress("");
    setFromCode("");
    setToCode("");
    setNotice(null);
  }, [signInEmail]);

  const data = address.data;
  const serverExpiresAt = data?.pendingExpiresAt ? timestampDate(data.pendingExpiresAt) : undefined;
  const serverOpen = !!data && data.pendingTo !== "" && !(dismissed !== null && dismissed === serverExpiresAt?.getTime());
  const pendingExpiresAt = sent?.expiresAt ?? serverExpiresAt;
  const open = !!sent || serverOpen;

  // Codes stop working at their expiry: say so then, without a reload.
  useEffect(() => {
    setExpired(false);
    if (!open || !pendingExpiresAt) return;
    const left = pendingExpiresAt.getTime() - Date.now();
    if (left <= 0) {
      setExpired(true);
      return;
    }
    const timer = setTimeout(() => setExpired(true), left);
    return () => clearTimeout(timer);
  }, [open, pendingExpiresAt?.getTime()]); // eslint-disable-line react-hooks/exhaustive-deps


  const refresh = () => queryClient.invalidateQueries({ queryKey: userServiceKeys.getConfirmationAddress.all });
  /** The server's state, read again; undefined when it cannot be read. */
  const reread = async (): Promise<GetConfirmationAddressResponse | undefined> => {
    await refresh();
    const r = await address.refetch();
    return r.error ? undefined : r.data;
  };
  const clearEntry = () => {
    setEditing(false);
    setSent(null);
    setNewAddress("");
    setFromCode("");
    setToCode("");
  };

  // This tab's request ended elsewhere (cancelled or completed in another
  // tab, or replaced): once a read newer than the send's own check no longer
  // has a request open, it is not shown as open here.
  useEffect(() => {
    if (sent?.verifiedAt && data && data.pendingTo === "" && address.dataUpdatedAt > sent.verifiedAt) {
      clearEntry();
      setNotice({ tone: "info", text: "That request is no longer open." });
    }
  }, [address.dataUpdatedAt]); // eslint-disable-line react-hooks/exhaustive-deps

  const ask = (to: string) => {
    setNotice(null);
    begin.mutate(
      { newAddress: to },
      {
        onSuccess: (res) => {
          setSent({
            fromSentTo: res.fromSentTo,
            toSentTo: res.toSentTo,
            oneCode: res.oneCode,
            expiresAt: res.expiresAt ? timestampDate(res.expiresAt) : undefined,
            verifiedAt: null,
          });
          setFromCode("");
          setToCode("");
          // A read started now replaces any started before the send.
          void reread().then(() => setSent((cur) => (cur ? { ...cur, verifiedAt: Date.now() } : cur)));
        },
        onError: async (err) => {
          if (codeOf(err) === Code.Unavailable && !hasErrorReason(err, "confirmation_address_not_available")) {
            // Some codes may have gone out. Whether a request is still open
            // is the server's to say: "withdrawn" only when it confirms none is.
            const now = await reread();
            setSent(null);
            setNotice(
              now && now.pendingTo === ""
                ? { tone: "error", text: "The codes could not all be sent, so the request was withdrawn. Try again in a minute." }
                : {
                    tone: "error",
                    text: "The codes could not all be sent, and a request may still be open. Cancel it below, or wait for it to expire, then try again.",
                  },
            );
            return;
          }
          setNotice({ tone: "error", text: messageOf(err) });
          if (hasErrorReason(err, "confirmation_address_moved")) void refresh();
        },
      },
    );
  };

  const confirm = (oneCode: boolean) => {
    setNotice(null);
    complete.mutate(
      { fromCode: fromCode.trim(), toCode: oneCode ? "" : toCode.trim() },
      {
        onSuccess: () => {
          clearEntry();
          setNotice({ tone: "info", text: "Your security code address is saved." });
          void refresh();
        },
        onError: async (err) => {
          if (!hasErrorReason(err, "confirmation_code_invalid")) {
            setNotice({ tone: "error", text: messageOf(err) });
            return;
          }
          // One answer for a wrong code and an ended request: the server's
          // state tells them apart (an ended request is no longer open).
          const now = await reread();
          if (now && now.pendingTo !== "") {
            setNotice({ tone: "error", text: "A code is not valid. Check both codes and try again." });
            return;
          }
          clearEntry();
          setNotice({
            tone: "error",
            text: "This request has ended: it expired, was replaced, or had too many wrong codes. Start again to get new codes.",
          });
        },
      },
    );
  };

  const withdraw = () => {
    setNotice(null);
    cancel.mutate(
      {},
      {
        onSuccess: (res) => {
          clearEntry();
          setNotice({ tone: "info", text: res.cancelled ? "The request was cancelled." : "No request was open." });
          void refresh();
        },
        onError: (err) => setNotice({ tone: "error", text: messageOf(err) }),
      },
    );
  };

  if (address.isLoading) {
    return (
      <Shell>
        <p className="text-muted-foreground" data-testid="confirmation-address-loading" aria-busy="true">
          Loading your security code address…
        </p>
      </Shell>
    );
  }
  if (address.error && hasErrorReason(address.error, "confirmation_address_not_available")) {
    return null;
  }
  if (address.error && hasErrorReason(address.error, "confirmation_address_person_only")) {
    return (
      <Shell>
        <p data-testid="confirmation-address-person-only">
          Sign in to the Reliant web app to see or change your security code address.
        </p>
      </Shell>
    );
  }
  if (address.error || !data) {
    return (
      <Shell>
        <div className="space-y-2" data-testid="confirmation-address-unreadable">
          <p>Your security code address could not be loaded.</p>
          <Button variant="secondary" size="sm" onClick={() => void address.refetch()} disabled={address.isFetching}>
            Try again
          </Button>
        </div>
      </Shell>
    );
  }

  const codesGo = (
    <p className="text-muted-foreground" data-testid="confirmation-address-delivery">
      Security codes are sent to your sign-in address
      {signInEmail ? (
        <>
          , <strong className="text-foreground">{signInEmail}</strong>
        </>
      ) : null}
      .
    </p>
  );

  let summary: React.ReactNode;
  switch (data.status) {
    case ConfirmationAddressStatus.SET:
      summary = (
        <>
          Saved address: <strong>{data.address}</strong>.
        </>
      );
      break;
    case ConfirmationAddressStatus.UNCONFIRMED:
      summary = "No security code address is saved yet. Verify your sign-in address, or another address.";
      break;
    case ConfirmationAddressStatus.NEEDS_CONFIRMATION:
      summary = (
        <>
          Verify an address. A code will be sent to <strong>{data.confirmFrom}</strong>.
        </>
      );
      break;
    default:
      summary = (
        <>
          This account has no address to verify a new one from. Contact{" "}
          <a className="underline" href={`mailto:${SUPPORT}?subject=${encodeURIComponent("Security code address")}`}>
            {SUPPORT}
          </a>{" "}
          for help.
        </>
      );
  }
  const canChange = data.status !== ConfirmationAddressStatus.UNAVAILABLE;

  // The open request: this tab's (just sent), or the server's (after a
  // reload, or from another tab).
  const request: Omit<Sent, "verifiedAt"> = sent ?? {
    fromSentTo: data.confirmFrom,
    toSentTo: data.pendingTo,
    oneCode: data.pendingOneCode,
  };

  return (
    <Shell>
      <p data-testid="confirmation-address-summary">{summary}</p>
      {/* With no address on the account, no code can be sent anywhere: nothing to say where. */}
      {data.status !== ConfirmationAddressStatus.UNAVAILABLE && codesGo}

      {notice && (
        <div
          role={notice.tone === "error" ? "alert" : "status"}
          data-testid="confirmation-address-notice"
          className={
            notice.tone === "error"
              ? "rounded-lg border border-destructive/20 bg-destructive/10 p-3"
              : "rounded-lg border border-border bg-background p-3"
          }
        >
          <p className={notice.tone === "error" ? "text-sm text-destructive-ink" : "text-sm"}>{notice.text}</p>
        </div>
      )}

      {open && expired ? (
        <div className="space-y-2" data-testid="confirmation-address-expired">
          <p>These codes have expired. Start again to get new ones.</p>
          <div className="flex flex-wrap gap-2">
            <Button
              size="sm"
              onClick={() => {
                setDismissed(serverExpiresAt?.getTime() ?? null);
                clearEntry();
                setEditing(true);
                void refresh();
              }}
            >
              Start again
            </Button>
          </div>
        </div>
      ) : open ? (
        <div className="space-y-3" data-testid="confirmation-address-codes">
          <p>
            {request.oneCode ? (
              <>
                Enter the code sent to <strong>{request.fromSentTo}</strong>.
              </>
            ) : (
              <>
                Enter the code sent to your current address, <strong>{request.fromSentTo}</strong>, and the code sent
                to the new address, <strong>{request.toSentTo}</strong>.
              </>
            )}
            {pendingExpiresAt ? <> Codes work until {formatTime(pendingExpiresAt)}.</> : null}
          </p>
          <Input
            aria-label={
              request.oneCode ? `Code sent to ${request.fromSentTo}` : `Code sent to your current address, ${request.fromSentTo}`
            }
            placeholder={request.oneCode ? "Code" : "Code from your current address"}
            autoComplete="one-time-code"
            value={fromCode}
            onChange={(e) => setFromCode(e.target.value)}
          />
          {!request.oneCode && (
            <Input
              aria-label={`Code sent to the new address, ${request.toSentTo}`}
              placeholder="Code from the new address"
              autoComplete="one-time-code"
              value={toCode}
              onChange={(e) => setToCode(e.target.value)}
            />
          )}
          <div className="flex flex-wrap gap-2">
            <Button
              size="sm"
              onClick={() => confirm(request.oneCode)}
              disabled={complete.isPending || !fromCode.trim() || (!request.oneCode && !toCode.trim())}
            >
              Confirm
            </Button>
            <Button variant="secondary" size="sm" onClick={withdraw} disabled={cancel.isPending}>
              Cancel request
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
          <div className="flex flex-wrap gap-2">
            <Button size="sm" onClick={() => ask(newAddress.trim())} disabled={begin.isPending || !newAddress.trim()}>
              Send codes
            </Button>
            <Button variant="secondary" size="sm" onClick={clearEntry}>
              Cancel
            </Button>
          </div>
        </div>
      ) : (
        canChange && (
          <div className="flex flex-wrap gap-2">
            {data.status === ConfirmationAddressStatus.UNCONFIRMED && signInEmail && (
              <Button size="sm" onClick={() => ask(signInEmail)} disabled={begin.isPending}>
                Verify my sign-in address
              </Button>
            )}
            <Button
              variant="secondary"
              size="sm"
              onClick={() => {
                setNotice(null);
                setEditing(true);
              }}
            >
              {data.status === ConfirmationAddressStatus.SET ? "Change" : "Use another address"}
            </Button>
          </div>
        )
      )}
    </Shell>
  );
}

function Shell({ children }: { children: React.ReactNode }) {
  return (
    <div className="rounded-lg border border-border bg-card p-6 space-y-4" data-testid="confirmation-address-section">
      <div className="flex items-start gap-3">
        <div className="p-2 rounded-lg border border-border/60 bg-background">
          <MailCheck className="w-5 h-5 text-muted-foreground" />
        </div>
        <div className="space-y-1">
          <h3 className="text-sm font-semibold">Security code address</h3>
          <p className="text-xs text-muted-foreground">
            Save and verify an address for the one-time codes that confirm changes to protected secrets, database
            restores, app deletion and change approvals.
          </p>
        </div>
      </div>
      <div className="space-y-3 text-sm">{children}</div>
    </div>
  );
}

function formatTime(d: Date): string {
  return d.toLocaleTimeString(undefined, { hour: "numeric", minute: "2-digit" });
}

function codeOf(err: unknown): Code | undefined {
  return err instanceof ConnectError ? err.code : undefined;
}

function messageOf(err: unknown): string {
  if (hasErrorReason(err, "confirmation_code_invalid")) {
    return "A code is not valid: it is wrong, expired or already used. Start again to get new codes.";
  }
  if (hasErrorReason(err, "confirmation_address_no_address")) {
    return `This account has no address to verify a new one from. Contact ${SUPPORT} for help.`;
  }
  if (hasErrorReason(err, "confirmation_address_moved")) {
    return "Your address on record changed while this was open. Start again.";
  }
  if (hasErrorReason(err, "confirmation_address_person_only")) {
    return "Sign in to the Reliant web app to see or change your security code address.";
  }
  if (hasErrorReason(err, "confirmation_address_not_available")) {
    return "Saving a security code address is not available right now.";
  }
  switch (codeOf(err)) {
    case Code.ResourceExhausted:
      return "Codes were sent a moment ago. Wait a minute, then try again.";
    case Code.InvalidArgument:
      return "Enter one email address that is not already saved.";
    case Code.Unavailable:
      return "This is not available right now. Try again in a minute.";
  }
  return "Something went wrong. Try again.";
}

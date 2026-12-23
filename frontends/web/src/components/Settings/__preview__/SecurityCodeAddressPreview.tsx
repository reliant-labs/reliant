// Copyright (c) 2026 Reliant Labs

/**
 * DEV-ONLY proving harness for the account page's Security code address
 * section. NOT a product surface.
 *
 * The real section on its real client, over a UserService overlay that
 * answers each state, so every state can be looked at in every colour scheme
 * and screenshotted (e2e/security-code-address-shots.spec.ts). Mock data only.
 *
 *   /settings-security-code-address-preview?case=saved      a saved address
 *   …?case=loading|unreadable|person-only|empty|unavailable
 *   …?case=pending      a request open after a reload (two codes)
 *   …?case=one-code     verifying the sign-in address (one code)
 *   …?case=expired      a request whose codes have expired
 *   …?case=not-sent     sending fails, and no request is open afterwards
 *   …?case=maybe-open   sending fails, and a request is still open afterwards
 *   …?case=wrong-code   a wrong code, the request still open
 *   …?case=ended        a code refused, the request no longer open
 *   …&dark=1&scheme=pure-black
 */

import { useEffect, useMemo } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { Code, ConnectError } from "@connectrpc/connect";

import { ConfirmationAddressStatus, UserService } from "@/gen/controlplane/services/user/v1/user_pb";
import { answering } from "@/fixtures/overlay";
import { FixturePreview } from "@/fixtures/preview";
import { SHOP_SERVE, shopPack } from "@/fixtures/shop";

import { ConfirmationAddressSection } from "../ConfirmationAddressSection";

const SHOP = shopPack();
const CONTROL = "rounded-md border border-border bg-background px-2 py-1 text-sm text-foreground";
const SCHEMES = ["reliant", "professional-blue", "refined-neutral", "modern-teal", "slate", "purple-classic", "pure-black"] as const;
export const CASES = [
  "loading",
  "unreadable",
  "person-only",
  "empty",
  "saved",
  "unavailable",
  "pending",
  "one-code",
  "expired",
  "not-sent",
  "maybe-open",
  "wrong-code",
  "ended",
] as const;
type Case = (typeof CASES)[number];

const SIGN_IN = "maria.lopez@example.com";
const ts = (ms: number) => ({ seconds: BigInt(Math.floor(ms / 1000)), nanos: 0 });
const reasoned = (reason: string, code: Code) => new ConnectError("refused", code, new Headers({ "x-forge-error-reason": reason }));

function overlay(which: Case, now: number) {
  const m = UserService.method;
  const saved = { status: ConfirmationAddressStatus.SET, address: "m***@lopez.dev", confirmFrom: "m***@lopez.dev" };
  const open = { pendingTo: "m***@work.example", pendingExpiresAt: ts(now + 8 * 60_000), pendingOneCode: false };
  // The state after a write: what the server shows next.
  let afterWrite = false;
  const get = () => {
    switch (which) {
      case "loading":
        return new Promise(() => {});
      case "unreadable":
        throw new ConnectError("unavailable", Code.Unavailable);
      case "person-only":
        throw reasoned("confirmation_address_person_only", Code.PermissionDenied);
      case "empty":
        return { status: ConfirmationAddressStatus.UNCONFIRMED, confirmFrom: "m***@example.com" };
      case "unavailable":
        return { status: ConfirmationAddressStatus.UNAVAILABLE };
      case "pending":
        return { ...saved, ...open };
      case "one-code":
        return { status: ConfirmationAddressStatus.UNCONFIRMED, confirmFrom: "m***@example.com", pendingTo: "m***@example.com", pendingExpiresAt: ts(now + 8 * 60_000), pendingOneCode: true };
      case "expired":
        return { ...saved, ...open, pendingExpiresAt: ts(now - 60_000) };
      case "maybe-open":
        return afterWrite ? { ...saved, ...open } : saved;
      case "wrong-code":
        return { ...saved, ...open };
      case "ended":
        return afterWrite ? saved : { ...saved, ...open };
      default:
        // After a send, the request it opened.
        return afterWrite ? { ...saved, ...open } : saved;
    }
  };
  return answering(
    "security-code-address",
    [m.getConfirmationAddress, m.beginConfirmationAddressChange, m.completeConfirmationAddressChange, m.cancelConfirmationAddressChange],
    (method) => {
      if (method === m.getConfirmationAddress) return get();
      if (method === m.beginConfirmationAddressChange) {
        afterWrite = true;
        if (which === "not-sent" || which === "maybe-open") throw new ConnectError("the codes could not all be sent", Code.Unavailable);
        return { fromSentTo: "m***@lopez.dev", toSentTo: "m***@work.example", expiresAt: ts(now + 10 * 60_000), oneCode: false };
      }
      if (method === m.completeConfirmationAddressChange) {
        afterWrite = true;
        if (which === "wrong-code" || which === "ended") throw reasoned("confirmation_code_invalid", Code.PermissionDenied);
        return { address: saved };
      }
      return { cancelled: true };
    },
  );
}

type PreviewSearch = { case?: string; dark?: string; scheme?: string };

export default function SecurityCodeAddressPreview() {
  const search = useSearch({ strict: false }) as PreviewSearch;
  const navigate = useNavigate();
  const which = (CASES as readonly string[]).includes(search.case ?? "") ? (search.case as Case) : "saved";
  const dark = !!search.dark && search.dark !== "0";
  const scheme = search.scheme ?? "reliant";
  const now = useMemo(() => Date.now(), []);
  const fixtures = useMemo(() => overlay(which, now), [which, now]);

  useEffect(() => {
    document.documentElement.classList.toggle("dark", dark);
    document.documentElement.setAttribute("data-color-scheme", scheme);
  }, [dark, scheme]);

  const go = (next: Record<string, unknown>) => void navigate({ to: ".", search: (prev: Record<string, unknown>) => ({ ...prev, ...next }), replace: true } as never);

  return (
    <FixturePreview key={which} pack={SHOP} overlay={fixtures} serve={SHOP_SERVE} signedIn>
      <div className="min-h-screen bg-background p-4 text-foreground sm:p-6">
        <div className="mb-4 flex flex-wrap items-center gap-3" data-testid="preview-controls">
          <select value={which} onChange={(e) => go({ case: e.target.value })} className={CONTROL}>
            {CASES.map((c) => (
              <option key={c} value={c}>
                {c}
              </option>
            ))}
          </select>
          <select value={scheme} onChange={(e) => go({ scheme: e.target.value })} className={CONTROL}>
            {SCHEMES.map((s) => (
              <option key={s} value={s}>
                {s}
              </option>
            ))}
          </select>
          <button type="button" onClick={() => go({ dark: dark ? undefined : "1" })} className={CONTROL}>
            {dark ? "Dark" : "Light"}
          </button>
        </div>
        <div className="mx-auto max-w-3xl space-y-3" data-testid="security-code-address-preview">
          <h2 className="text-section">Account</h2>
          <ConfirmationAddressSection signInEmail={SIGN_IN} />
        </div>
      </div>
    </FixturePreview>
  );
}

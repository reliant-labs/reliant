// Copyright (c) 2026 Reliant Labs

/**
 * The nav's Phone row: opens the page, and its own button calls at once.
 * During a call it shows the call's time instead. A phone chat that needs the
 * person puts a dot on it, since no other list has these chats.
 */

import { Phone } from "lucide-react";

import { useChat } from "../../hooks/chat-queries";
import { usePhoneNeedsYou } from "../../hooks/phone-queries";
import { chatShellRouteOf } from "../../lib/chatRoute";
import { phonePath } from "../../lib/paths";
import { SidebarRow } from "../Layout/sidebar/primitives";
import { isAtOrBelow } from "../Layout/sidebar/navLocation";
import { useCallClock } from "../Voice/callParts";
import { useVoiceCallStore } from "../Voice/voiceCallStore";
import { usePhoneCall } from "./usePhoneCall";

export interface PhoneNavItemProps {
  /** The desktop page on screen, or the one a phone's screen stands for. */
  pathname: string;
  onOpen: (href: string) => void;
  /** The row's button was pressed: a drawer closes. */
  onCall?: () => void;
}

export function PhoneNavItem({ pathname, onOpen, onCall }: PhoneNavItemProps) {
  const phone = usePhoneCall();
  const needsYou = usePhoneNeedsYou();
  const route = chatShellRouteOf(pathname);
  const { data: openChat } = useChat(route?.kind === "chat" ? route.chatId : undefined);
  if (!phone.available) return null;
  const href = phonePath();
  return (
    <SidebarRow
      icon={<Phone className="size-4" />}
      label="Phone"
      href={href}
      onClick={() => onOpen(href)}
      current={isAtOrBelow(pathname, href) || !!openChat?.phoneChat}
      testId="nav-phone"
      // Named by its content: "Phone", and what the trail says.
      ariaLabel={null}
      trail={
        phone.onCall ? (
          <CallTime />
        ) : needsYou > 0 ? (
          <span role="img" aria-label="A phone chat needs you" title="A phone chat needs you" className="size-2 rounded-full bg-warning" data-testid="nav-phone-needs-you" />
        ) : undefined
      }
      action={
        phone.onCall ? undefined : (
          <button
            type="button"
            aria-label="Start a call"
            data-testid="nav-phone-call"
            disabled={!phone.ready}
            onPointerEnter={phone.prepare}
            onPointerDown={phone.prepare}
            onFocus={phone.prepare}
            onClick={() => {
              phone.call();
              onCall?.();
            }}
            className="flex h-6 items-center rounded-md border border-border px-2 text-meta font-medium text-foreground hover:bg-foreground/5 focus:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50 touch:h-9 touch:px-3"
          >
            Call
          </button>
        )
      }
    />
  );
}

function CallTime() {
  const phase = useVoiceCallStore((s) => s.phase);
  const voice = useVoiceCallStore((s) => s.voice);
  const clock = useCallClock({ phase, voice });
  return (
    <span className="flex items-center gap-1.5" data-testid="nav-phone-on-call">
      <span className="size-2 rounded-full bg-info" aria-hidden />
      <span className="sr-only">On a call,</span>
      <span className="tabular-nums">{clock?.text ?? "Calling"}</span>
    </span>
  );
}

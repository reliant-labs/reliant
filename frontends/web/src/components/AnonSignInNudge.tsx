import { ArrowUpRight, ShieldCheck } from "lucide-react";
import { useLocation, useNavigate } from "@tanstack/react-router";
import Modal from "./forge-ui/modal";
import { useAnonSignInNudge } from "@/hooks/useAnonSignInNudge";
import { useSurface } from "@/lib/surfaceContext";
import { isClaimPath } from "@/lib/claimLink";
import { upgradePath } from "@/lib/paths";

/**
 * Anonymous-session sign-in nudge.
 *
 * A user who has not signed in yet runs on an anonymous Supabase session; their
 * chats and workspaces are tied to that browser session, so losing it loses
 * their work.
 * This periodically (escalating backoff: 1h → 24h → 7d → 30d → every 30d)
 * prompts them to attach a real identity via the EXISTING upgrade flow.
 *
 * Self-contained: it runs the schedule hook and renders the modal, so it can be
 * mounted once at the app root (sibling of ModalLayer) and be evaluated
 * app-wide. It renders nothing for signed-in / non-anon sessions.
 *
 * The primary CTA routes into the existing /upgrade flow (UpgradeAccount), which
 * links a real identity onto the current anonymous account and honors returnTo.
 * "Later" dismisses and advances the backoff stage.
 */
export function AnonSignInNudge() {
  const navigate = useNavigate();
  const { open, dismiss, close } = useAnonSignInNudge();
  // Mounted at the root, so it renders on `/m/*` too. The nudge is a
  // desktop-chrome-sized modal interrupting a phone screen, and the /upgrade
  // flow it routes into is not part of the mobile surface — suppress it there
  // rather than showing a dead end.
  const surface = useSurface();
  const { pathname } = useLocation();

  if (surface === "mobile" || surface === "embed") return null;
  // Mid-claim the browser holds the anonymous session ON PURPOSE, and the page
  // is already walking the person through the upgrade; a second prompt to do
  // the same thing over it is noise.
  if (isClaimPath(pathname)) return null;
  if (!open) return null;

  const handleSave = () => {
    // Close without advancing the stage — the user is acting on the prompt, not
    // deferring it. Route into the existing upgrade flow and bring them back to
    // wherever they were once an identity is attached.
    close();
    const returnTo = window.location.pathname + window.location.search;
    void navigate({ to: upgradePath(), search: { returnTo } });
  };

  return (
    <Modal
      open={open}
      onClose={dismiss}
      title="Save your account so you don't lose your work"
      size="sm"
    >
      <div className="flex flex-col gap-4 p-6">
        <div className="flex items-start gap-3">
          <div className="rounded-full bg-primary/10 p-2 text-primary-ink">
            <ShieldCheck className="h-5 w-5" />
          </div>
          <div className="flex-1 text-sm text-foreground">
            <p>
              Your chats and workspaces are tied to this browser session — save
              your account to keep them safe.
            </p>
          </div>
        </div>

        <div className="flex justify-end gap-2">
          <button
            type="button"
            onClick={dismiss}
            className="rounded-md border border-border px-4 py-2 text-sm text-foreground hover:bg-muted"
          >
            Later
          </button>
          <button
            type="button"
            onClick={handleSave}
            className="inline-flex items-center gap-1.5 rounded-md bg-primary px-4 py-2 text-sm font-medium text-primary-foreground hover:bg-primary/90"
          >
            Save my account
            <ArrowUpRight className="h-3.5 w-3.5" />
          </button>
        </div>
      </div>
    </Modal>
  );
}

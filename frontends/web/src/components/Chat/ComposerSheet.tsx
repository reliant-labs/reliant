import { useState, type ReactNode } from "react";
import { X } from "lucide-react";
import { dialogOpener } from "../../lib/dialogOpener";
import { useSurface } from "../../lib/surfaceContext";
import Modal from "../forge-ui/modal";

/**
 * Feature sheet: focus, Escape, restoration and portalling belong to Forge.
 * Safari never focuses a button on tap, so Forge's Modal finds <body> focused
 * when it opens and has no opener to restore. The tapped control is read while
 * this sheet renders, in the tap's task, and the Modal's `fallbackFocus` (what
 * it calls when there is no opener to restore) focuses it. Focusing it from an
 * effect here is too late: the Modal records its opener in a layout effect,
 * which runs before any effect of this wrapper.
 *
 * On the phone the sheet closes from a 44px `SheetCloseButton` in place of
 * the Modal's own ×, which is a 30px target.
 */
export function ComposerSheet({ title, onClose, children }: {
  title: string;
  onClose: () => void;
  children: ReactNode;
}) {
  const [opener] = useState(dialogOpener);
  const mobile = useSurface() === "mobile";
  return <Modal
    open
    title={title}
    onClose={onClose}
    fallbackFocus={() => opener?.focus()}
    size="md"
    sheetOnMobile
    className="composer-sheet"
    hideCloseButton={mobile}
    headerActions={mobile ? <SheetCloseButton onClose={onClose} /> : undefined}
  >
    <div className="min-w-0 space-y-3 pb-4">{children}</div>
  </Modal>;
}

/**
 * A phone sheet's close control: the Modal's × at a touch target's size
 * (explicit px, so the smallest Appearance step does not take it under 44px).
 */
export function SheetCloseButton({ onClose }: { onClose: () => void }) {
  return (
    <button
      type="button"
      onClick={onClose}
      aria-label="Close dialog"
      className="flex min-h-[44px] min-w-[44px] items-center justify-center rounded-md text-muted-foreground active:bg-foreground/5"
    >
      <X className="h-5 w-5" aria-hidden="true" />
    </button>
  );
}

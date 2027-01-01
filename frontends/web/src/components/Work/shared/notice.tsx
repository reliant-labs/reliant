// Copyright (c) 2026 Reliant Labs

/**
 * What a row had to say when it left the page. A refused write re-reads, and
 * the row that made it may be gone from what comes back: its reason, and
 * anything typed there that was not sent, is shown at the top of the page
 * instead.
 */

import { createContext, useCallback, useContext, useRef, useState, type ReactNode } from "react";

import AlertBanner from "@/components/forge-ui/alert_banner";

interface Notice {
  id: number;
  message: string;
  /** What was typed and not sent, to copy from. */
  unsent: string;
}

type Leave = (message: string, unsent?: string) => void;

const NoticeContext = createContext<Leave>(() => undefined);

export const useLeaveNotice = () => useContext(NoticeContext);

export function WorkNotices({ children }: { children: ReactNode }) {
  const [notices, setNotices] = useState<Notice[]>([]);
  const next = useRef(0);
  const leave = useCallback<Leave>((message, unsent = "") => {
    next.current += 1;
    const id = next.current;
    setNotices((current) => [...current, { id, message, unsent }]);
  }, []);
  return (
    <NoticeContext.Provider value={leave}>
      {notices.length > 0 && (
        <div className="sticky top-2 z-20 space-y-2">
          {notices.map((notice) => (
            <div key={notice.id} className="rounded-lg bg-background">
              <AlertBanner
                variant="error"
                title={notice.unsent ? notice.message : undefined}
                message={<span className="whitespace-pre-wrap break-words">{notice.unsent || notice.message}</span>}
                dismissible
                onDismiss={() => setNotices((current) => current.filter((n) => n.id !== notice.id))}
              />
            </div>
          ))}
        </div>
      )}
      {children}
    </NoticeContext.Provider>
  );
}

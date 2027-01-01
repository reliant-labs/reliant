import type { WorkIcon } from "@reliantlabs/app-core/work-navigation";
import { History, Inbox } from "lucide-react";

export const workIcons = { inbox: Inbox, history: History } satisfies Record<WorkIcon, typeof Inbox>;

/** Reads the GTM work waiting on the person for every screen's menu button (Gtm/shared/waiting.ts). Mounted once, by `MobileShell`; renders nothing. */

import { useGtmAccess } from "../Gtm/shared/access";
import { useGtmAttention } from "../Gtm/shared/attention";
import { usePublishGtmWaiting } from "../Gtm/shared/waiting";

export function MobileGtmWaitingSync() {
  usePublishGtmWaiting(useGtmAttention(useGtmAccess()));
  return null;
}

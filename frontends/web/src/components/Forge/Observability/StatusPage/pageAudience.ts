// Copyright (c) 2026 Reliant Labs

/**
 * WHO SEES WHAT IS POSTED: the words the incident and maintenance screens
 * use for "it shows on the page", which depend on whether the page itself
 * can be seen outside the organization (publication.ts mayBeSeenOutside).
 *
 * On a page known to be private, posting shows an update to nobody outside
 * the organization, so nothing says "within about a minute" there. Anything
 * not known to be private (public, being published or taken offline, an
 * older control plane, an unknown answer) keeps the public wording: telling
 * a person their words go out when they do not is the safe mistake, the
 * reverse is not. The context defaults to that cautious side.
 */

import { createContext, useContext } from "react";

import { PUBLIC_DELAY } from "./statusModel";

export const PageAudienceContext = createContext<boolean>(true);

/** Whether what is published on this page may be seen outside the organization now or within a minute. */
export const usePageSeenOutside = (): boolean => useContext(PageAudienceContext);

/**
 * Two verbs, never mixed: an UPDATE (or an incident, a window) is published;
 * the PAGE is made public. "Once it is published" could mean either, and
 * the two mean opposite things for who sees an update.
 */

/** The page is private: the sentence every "it shows" notice ends with instead. */
export const PRIVATE_PAGE_NOTE = "The status page is private, so only your organization sees it.";

/** The page is private: what changes if it is made public. */
export const IF_MADE_PUBLIC = "If the page is made public later, everyone does.";

/** On a private page, what every dialog that drafts adds: publishing the update does not reach anyone outside either. */
const PRIVATE_DRAFT_NOTE = "The status page is private: publishing the update shows it only to your organization. If the page is made public later, everyone sees it.";

export const audienceWords = (outside: boolean) => ({
  /** Open incident's description. */
  openIncident: outside
    ? "This drafts the incident and its first update. Nothing is public until a person publishes that update."
    : `This drafts the incident and its first update. ${PRIVATE_DRAFT_NOTE}`,
  /** Schedule maintenance's description. */
  scheduleMaintenance: outside
    ? "This drafts the window and its first update. Nothing is public until a person publishes that update."
    : `This drafts the window and its first update. ${PRIVATE_DRAFT_NOTE}`,
  /** A new or edited draft update's description. */
  draftUpdate: outside ? "This saves a draft. Nothing is public until a person publishes it." : `This saves a draft. ${PRIVATE_DRAFT_NOTE}`,
  /** Resolve incident's description. */
  draftResolution: outside
    ? "This drafts the resolution. The incident resolves when a person publishes it."
    : `This drafts the resolution. The incident resolves when a person publishes it. ${PRIVATE_DRAFT_NOTE}`,
  /** After an update of an incident or window is published. */
  published: outside ? `Published. The status page shows it ${PUBLIC_DELAY}.` : `Published. ${PRIVATE_PAGE_NOTE} ${IF_MADE_PUBLIC}`,
  /** After a draft is saved. */
  draftSaved: outside ? "Draft saved. Nothing is public until a person publishes it." : `Draft saved. ${PRIVATE_DRAFT_NOTE}`,
  /** The incident's components card: an override's reach. */
  overrideNote: outside
    ? "An override replaces what the probes measure on the public page, labelled, while this incident is published and not resolved."
    : `An override replaces what the probes measure on the status page, labelled, while this incident is published and not resolved. ${PRIVATE_PAGE_NOTE}`,
  /** After a published update is hidden. */
  hidden: outside ? `Hidden. It leaves the status page ${PUBLIC_DELAY}.` : "Hidden. It no longer shows on the status page.",
  /** The hide dialog's description. */
  hideDescription: outside
    ? `It leaves the public page ${PUBLIC_DELAY} and stays here, marked hidden, with your reason. To correct it, publish a new update.`
    : "It no longer shows on the status page, and stays here, marked hidden, with your reason. To correct it, publish a new update.",
  /** An incident's or window's tag: whether the page shows it. */
  onPage: (isPublic: boolean) => (outside ? (isPublic ? "On the public page" : "Not public") : isPublic ? "On the page (private)" : "Not on the page"),
  /** After a published window is changed. */
  windowSaved: outside ? `Saved. The status page shows the change ${PUBLIC_DELAY}.` : `Saved. ${PRIVATE_PAGE_NOTE}`,
  /** After a published window is ended early. */
  windowEnded: outside ? `Ended. The status page shows it completed ${PUBLIC_DELAY}; publish a Completed update to tell your users.` : "Ended. Publish a Completed update to say the work is done.",
  /** After a published window is cancelled. */
  windowCancelled: outside ? `Cancelled. It leaves the status page ${PUBLIC_DELAY}.` : "Cancelled. It no longer shows on the status page.",
  /** The edit dialog's description for a published window. */
  windowEditPublished: outside
    ? `It is published: the status page shows the change ${PUBLIC_DELAY}. Publish an update too if your users should hear why.`
    : `It is published on the status page, which is private: nobody outside your organization sees the change. Publish an update too if your users should hear why.`,
  /** The end-now confirmation for a published window. */
  windowEndConfirm: outside
    ? "The window ends now: the status page shows it completed, and its alert silence ends. Publish a Completed update to tell your users the work is done."
    : "The window ends now and its alert silence ends. Publish a Completed update to say the work is done.",
});

// Copyright (c) 2026 Reliant Labs

/** The Projects page's apps without a project (services/projects/projectsPage.ts), as a place a link can go. */

/** Brings its heading into sight. Nothing when the page is not the one on screen. */
export function scrollToAppsSection(): void {
  document.getElementById("projects-section-apps")?.scrollIntoView?.({ block: "start" });
}

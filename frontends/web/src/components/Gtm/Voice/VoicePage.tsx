// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Voice (`/gtm/voice`): how the org's drafts sound and what they lead
 * with. Every drafting run reads both: the style guides (StyleGuides), which
 * only a person writes, and the messaging angles (Angles), which an agent may
 * draft and only a person makes active.
 */

import PageHeader from "@/components/forge-ui/page_header";

import { GtmShell } from "../shared/GtmShell";
import { AnglesSection } from "./Angles";
import { StyleGuidesSection } from "./StyleGuides";

export function VoicePage() {
  return (
    <GtmShell page="voice">
      <VoiceView />
    </GtmShell>
  );
}

export function VoiceView() {
  return (
    <>
      <PageHeader title="Voice" meta={<span>How your drafts sound, and what they lead with. Agents read this before they write anything.</span>} className="" />
      <StyleGuidesSection />
      <AnglesSection />
    </>
  );
}

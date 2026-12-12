// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Settings › Links: the switch is off until a person turns it on, it
 * cannot be turned on with no first-party domain, a write keeps the rest of
 * the settings, and each channel says what its links get.
 */

import { create } from "@bufbuild/protobuf";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { GtmLinkSettingsSchema, GtmSettingsSchema, GtmUtmEmailContent } from "@/gen/reliant/v1/gtm_crm_pb";
import { GtmChannelLinkTagging, GtmChannelSchema, GtmFirstPartySourcesSchema } from "@/gen/reliant/v1/gtm_pb";

import { renderGtm, TEST_ORG } from "../../shared/__tests__/gtmHarness";
import { channelTagging, LinksSettings } from "../LinksSettings";

afterEach(() => cleanup());

const linkedin = create(GtmChannelSchema, { id: "c1", key: "linkedin", name: "LinkedIn", channelTypes: ["social"] });
const hn = create(GtmChannelSchema, { id: "c2", key: "hacker-news", name: "Hacker News", channelTypes: ["forum", "community"] });
const blog = create(GtmChannelSchema, { id: "c3", key: "blog", name: "Blog", channelTypes: ["blog", "content"] });

function reads(enabled: boolean, domains: string[]) {
  return {
    "GtmService.GetGtmSettings": {
      response: {
        settings: create(GtmSettingsSchema, {
          orgId: TEST_ORG,
          revision: 2,
          crmIncludeBodies: true,
          links: create(GtmLinkSettingsSchema, { taggingEnabled: enabled, skipChannelTypes: ["forum", "community"], emailContent: GtmUtmEmailContent.CAMPAIGN }),
        }),
      },
    },
    "GtmService.GetFirstPartySources": { response: { sources: create(GtmFirstPartySourcesSchema, { domains }) } },
    "GtmService.ListChannels": { response: { channels: [linkedin, hn, blog] } },
  };
}

describe("LinksSettings", () => {
  it("turns tagging on at the revision read, keeping the other settings", async () => {
    const update = vi.fn(() => ({ settings: {} }));
    renderGtm(<LinksSettings />, { ...reads(false, ["acme.dev"]), "GtmService.UpdateGtmSettings": update });
    expect(await screen.findByText("Your domains: acme.dev, and their subdomains.")).toBeInTheDocument();
    const toggle = screen.getByRole("switch", { name: /Tag links to our sites/ });
    await waitFor(() => expect(toggle).toBeEnabled());
    fireEvent.click(toggle);
    await waitFor(() => expect(update).toHaveBeenCalled());
    expect(update).toHaveBeenCalledWith(
      expect.objectContaining({ orgId: TEST_ORG, expectedRevision: 2, crmIncludeBodies: true, links: expect.objectContaining({ taggingEnabled: true }) }),
    );
  });

  it("cannot be turned on with no first-party domain, and says where to add one", async () => {
    renderGtm(<LinksSettings />, reads(false, []));
    expect(await screen.findByTestId("gtm-links-no-domains")).toHaveTextContent("No first-party domain is set");
    expect(screen.getByRole("switch", { name: /Tag links to our sites/ })).toBeDisabled();
  });

  it("shows what each channel's links get", async () => {
    renderGtm(<LinksSettings />, reads(true, ["acme.dev"]));
    const list = await screen.findByTestId("gtm-links-channels");
    expect(within(list).getByText("utm_source=linkedin, utm_medium=social")).toBeInTheDocument();
    expect(within(list).getByText("Not tagged")).toBeInTheDocument();
    expect(within(list).getByText("Not tagged: it is your own site")).toBeInTheDocument();
  });
});

describe("channelTagging", () => {
  it("follows a channel's own say over the org's skipped types", () => {
    const tagged = create(GtmChannelSchema, { ...hn, linkTagging: GtmChannelLinkTagging.TAG, utmSource: "hn" });
    expect(channelTagging(tagged, ["forum"])).toBe("utm_source=hn, utm_medium=social");
    const skipped = create(GtmChannelSchema, { ...linkedin, linkTagging: GtmChannelLinkTagging.SKIP });
    expect(channelTagging(skipped, [])).toBe("Not tagged");
    expect(channelTagging(create(GtmChannelSchema, { key: "pod", channelTypes: ["podcast"], utmMedium: "audio" }), [])).toBe("utm_source=pod, utm_medium=audio");
  });
});

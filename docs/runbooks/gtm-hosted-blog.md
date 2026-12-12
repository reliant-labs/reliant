# Hosted blog: post-deploy verification and containment

## Status and prerequisites

These are planned operator checks, not results already obtained. Successful production hosting verification remains pending cp#4919 deployment. Before hosting support is deployed, expect “This deployment cannot host a blog” in GTM settings and the item's Blog section; that expected unavailable state does not prove publication delivery.

Use only an authorized canary org, an approved test post and an authorized test domain. Record the environment, deployed application and hosting versions, time, org/channel/item identifiers, site identifiers, platform hostname, custom domain, returned URLs, HTTP statuses and observed results. Do not use customer content as a probe.

## Post-merge check

1. After hosting support is deployed, open **GTM → Settings → Blog** in the canary org. Set Title, Description, Author line and an eligible active Channel, then select **Set up the blog**. Refresh the settings after the platform assigns its HTTPS address. Record the address and any publish error or stale indicator.
2. Create a long post on that channel with a unique, harmless marker in its approved content. Approve it and leave it unscheduled (or due now), then press **Publish to blog** in the item's **Blog** section. Fetch the returned HTTPS post URL and the blog index over the network. Confirm the rendered title and body match the approved content, the marker is present, the index links to the post, the publication is published, and Blog settings show neither a publish error nor a stale indicator. A UI success alone is insufficient.
3. Select **Take off the blog**. Fetch the former post URL, index, `/feed.xml` and `/sitemap.xml` again. Verify the withdrawn content is no longer served and its links/entry disappear from index, feed and sitemap; record the former post URL's response. Do not treat a cached page still serving the marker as successful withdrawal.
4. Follow **Domains page** from Blog settings to the existing site's domain controls. Bind the authorized test domain and verify DNS resolution and valid HTTPS/TLS for it. Refresh Blog settings so the current domain is read; an address change marks the rendered blog stale. Republish the approved canary post. If a fresh render of an already live post is needed, withdraw it and publish it again; do not assume rereading settings updates hosted files.
5. Fetch the post, index, `/feed.xml`, `/sitemap.xml` and `/robots.txt` through both the platform hostname and custom domain. Check delivery and any redirects. The current HTTPS origin must appear in canonical and `og:url` tags (index `/`, post `/<slug>/`), feed absolute links and sitemap locations; robots must advertise that origin's `/sitemap.xml`. The feed link on HTML pages must use that origin too. No absolute URL should retain the previous origin. A platform-hostname request may deliver the same content with custom-domain canonical URLs; canonical origin is the current blog origin, not necessarily the requested hostname.
6. Repeat withdrawal and verify removal from **every** serving hostname, including the former origin if still reachable. Confirm the publication is no longer published and settings have no publish error or stale indicator. Preserve the observations alongside the release record.
7. After deployment, the authorized deployment operator must run `reliant forge obs check <env> --wait --json` for the actual hosting environment (this repository does not declare a production deploy target). Exit 0 proves the observability check; exit 1 requires investigation and repair; exit 2 is **not proven good** (including low traffic or a thin baseline); exit 8 requires a later check after the window closes. Unavailable or insufficient evidence is never a pass. Observability does not replace the URL checks above.

## Rollback and containment

- On any failed check, stop new publish actions and pause the canary org's `blog-publisher` workflow so scheduled posts cannot add content during containment. Cancel held canary publications and use **Take off the blog** for affected live posts. Fetch their URLs, index, feed and sitemap through every serving hostname to verify removal.
- For a bad domain change, restore the known-good site domain binding and DNS using the existing Domains controls. Verify DNS/TLS, refresh Blog settings, republish to regenerate absolute links, and repeat the platform/custom-domain URL checks above before resuming publishing.
- If withdrawal or republishing fails, escalate to the authorized hosting operator for containment through existing site-serving controls. Keep publishing paused and record affected hostnames and reachable content. Do not declare rollback complete while unsafe content remains reachable.
- Reverting application code alone does **not** remove an already hosted static site. Retain the additive migrations and publication records; do not drop tables or erase the records needed to identify and withdraw hosted content. Any application rollback must be paired with verified serving-side containment.

## Implementation references

- [Blog settings UI](../../frontends/web/src/components/Gtm/Settings/BlogSettings.tsx) and [item publication controls](../../frontends/web/src/components/Gtm/shared/HostedBlogStep.tsx).
- [Address refresh semantics](../../internal/gtm/blog.go) (`GetBlog`, lines 84–87) and [static renderer](../../internal/gtm/blogsite/site.go) (post paths, canonical metadata, feed, sitemap and robots).

// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Positioning & facts (`/gtm/positioning`; the plan's "Settings"): the
 * positioning every draft starts from (GetPositioning / UpdatePositioning),
 * and the facts copy may claim (ListClaims), each with its source. Facts have
 * tiers: UNVERIFIED (proposed), SOURCED (first-party evidence and the words
 * quoted from it, which an agent may set; claim checks accept it for
 * first-party product claims only) and VERIFIED, which needs the evidence
 * (UpsertClaim status VERIFIED with source_url and source_kind; a comparison
 * needs a primary third-party source). A person verifies by vouching for it;
 * an agent only when the server finds its quote at the source itself, and
 * such a fact is badged "Verified by agent" with how, for a person to verify
 * themselves or mark unverified. A fact an agent added is
 * badged, and so is a positioning an agent drafted, with its history: the
 * diff against the revision before, and a person's restore. A person or an
 * agent sets the org's first-party sources (its own domains and repos), which
 * a sourced fact's evidence must be on; an agent's are marked with its chat,
 * and a person changes or clears them. With none set, nothing can be sourced.
 * Below the facts, the metrics an org records by hand (MetricsSection).
 */

import { Code } from "@connectrpc/connect";
import { Bot, Code2, Pencil } from "lucide-react";
import { useMemo, useState } from "react";

import Button from "@/components/forge-ui/button";
import Card, { CardBody, CardHeader } from "@/components/forge-ui/card";
import Combobox from "@/components/forge-ui/combobox";
import DataTable, { type DataTableColumn } from "@/components/forge-ui/data_table";
import EmptyState from "@/components/forge-ui/empty_state";
import Input from "@/components/forge-ui/input";
import Link from "@/components/forge-ui/link";
import PageHeader from "@/components/forge-ui/page_header";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import Tag from "@/components/forge-ui/tag";
import Textarea from "@/components/forge-ui/textarea";
import { GtmActorKind } from "@/gen/reliant/v1/gtm_common_pb";
import {
  GtmBusinessModel,
  GtmBusinessType,
  GtmClaimCategory,
  GtmClaimSourceKind,
  GtmClaimStatus,
  GtmVerificationMethod,
  type GtmClaim,
  type GtmFirstPartySources,
  type GtmPositioning,
} from "@/gen/reliant/v1/gtm_pb";
import {
  useGetFirstPartySources,
  useGetPositioning,
  useListClaims,
  useUpdateFirstPartySources,
  useUpdatePositioning,
  useUpsertClaim,
} from "@/hooks/gtm-service-hooks_gen";
import { chatPath } from "@/lib/paths";

import { draftPositioningPrompt, POSITIONING_ASK_PROMPT } from "../shared/askAgent";
import { AskAgentButton } from "../shared/AskAgentButton";
import { GtmShell, useGtmOrgId } from "../shared/GtmShell";
import { MetricsSection } from "./MetricsSection";
import { DraftedByAgentTag, PositioningHistory } from "./PositioningHistory";
import { PersonActionButton, PersonActionDialog } from "../shared/PersonAction";
import { BUSINESS_MODELS, BUSINESS_TYPES, businessModelLabel, businessTypeLabel, ClaimStatusBadge, formatDay, OutboundLink } from "../shared/ui";
import { useGtmWriteError } from "../shared/writes";

/** The most facts the table lists; the list's own page limit (ListClaimsRequest.page_size). */
const CLAIMS_PAGE = 500;

const SOURCE_KINDS: { value: GtmClaimSourceKind; label: string }[] = [
  { value: GtmClaimSourceKind.DOCS, label: "Docs" },
  { value: GtmClaimSourceKind.PRICING_CATALOG, label: "Pricing catalog" },
  { value: GtmClaimSourceKind.CODE, label: "Code" },
  { value: GtmClaimSourceKind.PRIMARY_THIRD_PARTY, label: "Primary third-party source" },
  { value: GtmClaimSourceKind.PRODUCT_PAGE, label: "Product page" },
];
const sourceKindLabel = (kind: GtmClaimSourceKind) => SOURCE_KINDS.find((k) => k.value === kind)?.label;

/** The host a source URL points at, so the link says where it goes; "" when it is not a URL. */
function sourceHost(url: string): string {
  try {
    return new URL(url).hostname;
  } catch {
    return "";
  }
}

/** The first-party lists as typed: one entry per line or comma. */
const splitList = (s: string) =>
  s
    .split(/[\n,]/)
    .map((v) => v.trim())
    .filter(Boolean);

type ClaimRow = GtmClaim & Record<string, unknown>;

/** An agent's verification: the server found its quote at the source itself. */
const agentVerified = (c: GtmClaim) => c.status === GtmClaimStatus.VERIFIED && c.verifiedByKind === GtmActorKind.AGENT;

/** How the server checked an agent's verification, and when. */
function AgentVerification({ claim }: { claim: GtmClaim }) {
  const how =
    claim.verificationMethod === GtmVerificationMethod.CODE_PERMALINK
      ? "Quote found in the file at its commit"
      : `Quote found${sourceHost(claim.sourceUrl) ? ` on ${sourceHost(claim.sourceUrl)}` : " at the source"}`;
  return (
    <span className="flex flex-col items-start gap-1" data-testid="gtm-fact-agent-verified">
      <Tag icon={<Bot className="size-3" aria-hidden="true" />}>Verified by agent</Tag>
      <span className="text-xs text-ink-muted">
        {how}, {formatDay(claim.verifiedAt)}
      </span>
    </span>
  );
}

/** Marks an agent's verification unverified: a person reverting it (an agent may verify it again). */
function UnverifyButton({ claim }: { claim: GtmClaim }) {
  const orgId = useGtmOrgId();
  const onError = useGtmWriteError();
  const upsert = useUpsertClaim({ onError });
  return (
    <Button
      variant="ghost"
      size="xs"
      loading={upsert.isPending}
      aria-label={`Mark unverified: ${claim.text}`}
      onClick={() => upsert.mutate({ orgId, id: claim.id, expectedRevision: claim.revision, status: GtmClaimStatus.UNVERIFIED })}
    >
      Mark unverified
    </Button>
  );
}

export function PositioningPage() {
  return (
    <GtmShell page="positioning">
      <PositioningView />
    </GtmShell>
  );
}

export function PositioningView() {
  const orgId = useGtmOrgId();
  const positioningQ = useGetPositioning({ orgId }, { enabled: !!orgId });
  const claimsQ = useListClaims({ orgId, pageSize: CLAIMS_PAGE }, { enabled: !!orgId });
  const [verifying, setVerifying] = useState<GtmClaim | null>(null);
  const claims = useMemo(() => claimsQ.data?.claims ?? [], [claimsQ.data]);
  const verified = claims.filter((c) => c.status === GtmClaimStatus.VERIFIED).length;
  const sourcedCount = claims.filter((c) => c.status === GtmClaimStatus.SOURCED).length;
  const byAgent = claims.filter(agentVerified).length;

  const columns: DataTableColumn<ClaimRow>[] = useMemo(
    () => [
      {
        key: "text",
        header: "Fact",
        stackTitle: true,
        render: (_, row) => (
          <span className="block whitespace-normal py-1">
            <span className="block text-ink">{row.text}</span>
            {row.notes && <span className="mt-0.5 block text-xs text-ink-muted">{row.notes}</span>}
            {row.createdByKind === GtmActorKind.AGENT && (
              <span className="mt-1 block">
                <Tag icon={<Bot className="size-3" aria-hidden="true" />}>Added by agent</Tag>
              </span>
            )}
          </span>
        ),
      },
      {
        key: "sourceUrl",
        header: "Source",
        width: "240px",
        render: (_, row) => (
          <span className="block whitespace-normal text-ink-muted">
            {row.sourceUrl ? (
              <OutboundLink url={row.sourceUrl} className="break-all underline underline-offset-2">
                {sourceKindLabel(row.sourceKind) ? (
                  <>
                    {sourceKindLabel(row.sourceKind)}
                    {sourceHost(row.sourceUrl) && <span data-testid="gtm-fact-source-host"> · {sourceHost(row.sourceUrl)}</span>}
                  </>
                ) : (
                  row.sourceUrl
                )}
              </OutboundLink>
            ) : (
              "No source yet"
            )}
            {row.excerpt && (
              <blockquote className="mt-1 border-l-2 border-border-strong pl-2 text-xs italic text-ink-muted" data-testid="gtm-fact-excerpt">
                “{row.excerpt}”
              </blockquote>
            )}
          </span>
        ),
      },
      {
        key: "status",
        header: "Verified",
        width: "200px",
        render: (_, row) => (
          <span className="flex flex-col items-start gap-1">
            <ClaimStatusBadge status={row.status} />
            {agentVerified(row) && <AgentVerification claim={row} />}
            {row.status === GtmClaimStatus.VERIFIED && !agentVerified(row) && row.verifiedBy && (
              <span className="text-xs text-ink-muted">
                {row.verifiedBy}, {formatDay(row.verifiedAt)}
              </span>
            )}
          </span>
        ),
      },
      {
        key: "actions",
        header: "Actions",
        srHeader: true,
        interactive: true,
        width: "120px",
        render: (_, row) =>
          row.status === GtmClaimStatus.UNVERIFIED || row.status === GtmClaimStatus.SOURCED ? (
            <PersonActionButton action="verify" size="xs" subject={row.text} onClick={() => setVerifying(row)} />
          ) : agentVerified(row) ? (
            <span className="flex flex-col items-start gap-1">
              <PersonActionButton action="verify" size="xs" subject={row.text} onClick={() => setVerifying(row)} />
              <UnverifyButton claim={row} />
            </span>
          ) : null,
      },
    ],
    [],
  );

  return (
    <>
      {/* The actions wrap under the title on a phone, as on Campaigns. */}
      <div className="flex flex-wrap items-start justify-between gap-x-4 gap-y-3">
        <PageHeader title="Positioning & facts" meta={<span>What every draft starts from, and what copy may claim.</span>} className="" />
        <div className="flex flex-wrap gap-2">
          <AskAgentButton slug="facts" label="Research facts" prompt={POSITIONING_ASK_PROMPT} />
          <AskAgentButton slug="positioning" label="Draft from our code and site" icon={<Code2 />} prompt={draftPositioningPrompt} />
        </div>
      </div>
      {positioningQ.isPending ? (
        <SkeletonLoader variant="card" />
      ) : positioningQ.isError && positioningQ.error.code !== Code.NotFound ? (
        <EmptyState title="Couldn't load the positioning" description="Something went wrong reading it." actionLabel="Try again" onAction={() => void positioningQ.refetch()} />
      ) : (
        <PositioningCard key={positioningQ.data?.positioning?.revision ?? 0} positioning={positioningQ.data?.positioning} />
      )}

      <FirstPartySourcesCard />

      <section aria-labelledby="gtm-facts" className="space-y-3">
        <div className="flex flex-wrap items-baseline justify-between gap-2">
          <h2 id="gtm-facts" className="text-base font-semibold text-ink">
            Facts
          </h2>
          {claimsQ.isSuccess && (
            <span className="text-sm text-ink-muted">
              {verified} of {claims.length} verified{byAgent ? ` (${byAgent} by an agent, on a quote the server found at the source)` : " by a person"}{sourcedCount ? `, ${sourcedCount} sourced` : ""}. Claim checks accept verified facts, and sourced ones for first-party product claims only.
            </span>
          )}
        </div>
        {claimsQ.isError ? (
          <EmptyState title="Couldn't load the facts" description="Something went wrong reading this org's facts." actionLabel="Try again" onAction={() => void claimsQ.refetch()} />
        ) : (
          <DataTable
            columns={columns}
            data={claims as ClaimRow[]}
            loading={claimsQ.isPending}
            getRowKey={(row) => row.id}
            layout="fixed"
            stacked
            ariaLabel="Facts"
            emptyMessage="No facts yet. The agent proposes them as it drafts; a person verifies each against its source."
          />
        )}
        {claimsQ.data?.nextPageToken ? (
          <p className="text-xs text-ink-muted" data-testid="gtm-facts-truncated">
            Showing the first {CLAIMS_PAGE} facts.
          </p>
        ) : null}
      </section>

      <MetricsSection />
      {verifying && <VerifyDialog key={verifying.id} claim={verifying} onClose={() => setVerifying(null)} />}
    </>
  );
}

const SELECT =
  "h-9 w-full rounded-md border border-border-strong bg-surface px-2.5 text-sm text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring sm:w-72";

/**
 * The positioning, read or edited: the statement, the audiences, and the
 * business profile (what kind of business, how it makes money), which the
 * strategy library's "Fits my business" reads. None yet is revision 0: the
 * first save creates it. A save sends the whole record.
 */
function PositioningCard({ positioning }: { positioning: GtmPositioning | undefined }) {
  const orgId = useGtmOrgId();
  const [editing, setEditing] = useState(false);
  const [text, setText] = useState(positioning?.positioningMd ?? "");
  const [audiences, setAudiences] = useState((positioning?.audiences ?? []).join(", "));
  const [businessType, setBusinessType] = useState<GtmBusinessType>(positioning?.businessType ?? GtmBusinessType.UNSPECIFIED);
  const [models, setModels] = useState<GtmBusinessModel[]>(positioning?.businessModels ?? []);
  const toggleModel = (m: GtmBusinessModel) => setModels((cur) => (cur.includes(m) ? cur.filter((x) => x !== m) : [...cur, m]));
  const onError = useGtmWriteError();
  const update = useUpdatePositioning({ onSuccess: () => setEditing(false), onError });
  const reset = () => {
    setText(positioning?.positioningMd ?? "");
    setAudiences((positioning?.audiences ?? []).join(", "));
    setBusinessType(positioning?.businessType ?? GtmBusinessType.UNSPECIFIED);
    setModels(positioning?.businessModels ?? []);
    setEditing(false);
  };
  const save = () =>
    update.mutate({
      orgId,
      expectedRevision: positioning?.revision ?? 0,
      positioningMd: text,
      audiences: audiences
        .split(",")
        .map((a) => a.trim())
        .filter(Boolean),
      businessType,
      // In the proto's order, each once.
      businessModels: BUSINESS_MODELS.map((m) => m.id).filter((m) => models.includes(m)),
    });
  const statement = positioning?.positioningMd.trim() ?? "";

  return (
    <Card>
      <CardHeader
        title="Positioning"
        description={positioning?.updatedBy ? `Last edited by ${positioning.updatedBy}, ${formatDay(positioning.updatedAt)}` : undefined}
        actions={
          editing ? (
            <div className="flex gap-2">
              <Button variant="secondary" size="sm" onClick={reset} disabled={update.isPending}>
                Cancel
              </Button>
              <Button variant="primary" size="sm" onClick={save} loading={update.isPending}>
                Save
              </Button>
            </div>
          ) : (
            <Button variant="ghost" size="sm" leftIcon={<Pencil />} onClick={() => setEditing(true)}>
              Edit
            </Button>
          )
        }
      />
      <CardBody>
        {!editing && positioning?.updatedByKind === GtmActorKind.AGENT && (
          <p className="mb-3 flex flex-wrap items-center gap-2 text-xs text-ink-muted" data-testid="gtm-positioning-drafted-by-agent">
            <DraftedByAgentTag />
            The latest revision is an agent's draft. Its changes are below; restore an earlier revision if it is wrong.
          </p>
        )}
        {editing ? (
          <div className="space-y-3">
            <Textarea aria-label="Positioning" value={text} onChange={(e) => setText(e.target.value)} rows={9} resize="vertical" />
            <label className="block text-sm font-medium text-ink" htmlFor="gtm-audiences">
              Audiences <span className="font-normal text-ink-muted">(comma-separated)</span>
            </label>
            <Input id="gtm-audiences" value={audiences} onChange={(e) => setAudiences(e.target.value)} />
            <label className="block space-y-1.5 text-sm" htmlFor="gtm-business-type">
              <span className="block font-medium text-ink">Business type</span>
              <select id="gtm-business-type" className={SELECT} value={businessType} onChange={(e) => setBusinessType(Number(e.target.value) as GtmBusinessType)}>
                <option value={GtmBusinessType.UNSPECIFIED}>Not set</option>
                {BUSINESS_TYPES.map((t) => (
                  <option key={t.id} value={t.id}>
                    {t.label}
                  </option>
                ))}
              </select>
            </label>
            <fieldset className="space-y-1.5 text-sm">
              <legend className="font-medium text-ink">Business models</legend>
              <div className="flex flex-wrap gap-x-4 gap-y-2">
                {BUSINESS_MODELS.map((m) => (
                  <label key={m.id} className="inline-flex items-center gap-2 text-ink">
                    <input type="checkbox" className="size-4 accent-ink" checked={models.includes(m.id)} onChange={() => toggleModel(m.id)} />
                    {m.label}
                  </label>
                ))}
              </div>
            </fieldset>
          </div>
        ) : (
          <>
            {statement ? (
              <div className="max-w-prose space-y-3 text-sm leading-relaxed text-ink" data-testid="gtm-positioning">
                {statement.split(/\n\s*\n/).map((p, i) => (
                  <p key={i} className="whitespace-pre-wrap">
                    {p}
                  </p>
                ))}
              </div>
            ) : (
              <p className="text-sm text-ink-muted">No positioning yet. Write what every draft should start from.</p>
            )}
            <BusinessProfile positioning={positioning} />
            {(positioning?.audiences.length ?? 0) > 0 && (
              <div className="mt-4 flex flex-wrap items-center gap-2">
                <span className="text-xs text-ink-muted">Audiences</span>
                {positioning!.audiences.map((a) => (
                  <Tag key={a}>{a}</Tag>
                ))}
              </div>
            )}
            <PositioningHistory positioning={positioning} />
          </>
        )}
      </CardBody>
    </Card>
  );
}

/**
 * Who set the first-party sources: a person, or an agent (with its chat, and
 * the person who said yes when it changed a person's lists).
 */
function FirstPartySetBy({ sources }: { sources: GtmFirstPartySources }) {
  if (sources.revision === 0) return null;
  const when = formatDay(sources.updatedAt);
  if (sources.updatedByKind !== GtmActorKind.AGENT) {
    return (
      <p className="mb-3 text-xs text-ink-muted" data-testid="gtm-first-party-set-by">
        Set by {sources.updatedBy}, {when}
      </p>
    );
  }
  return (
    <p className="mb-3 flex flex-wrap items-center gap-2 text-xs text-ink-muted" data-testid="gtm-first-party-set-by">
      <Tag icon={<Bot className="size-3" aria-hidden="true" />}>Set by an agent</Tag>
      <span>
        {sources.updatedChatId ? (
          <Link href={chatPath(sources.updatedChatId)} className="underline underline-offset-2">
            in a chat for {sources.updatedBy}
          </Link>
        ) : (
          `with ${sources.updatedBy}'s access token`
        )}
        {sources.confirmedByPerson && `, confirmed by ${sources.updatedBy}`}, {when}. Check them, and edit or clear any that are not yours.
      </span>
    </p>
  );
}

/**
 * The org's first-party sources (GetFirstPartySources /
 * UpdateFirstPartySources, a person's or an agent's): the domains and repos
 * that are the org's own. A sourced fact's page must be on one of the
 * domains, and its code permalink under one of the repos; with none set,
 * nothing can be sourced and an agent proposes unverified facts only.
 */
function FirstPartySourcesCard() {
  const orgId = useGtmOrgId();
  const sourcesQ = useGetFirstPartySources({ orgId }, { enabled: !!orgId });
  const sources = sourcesQ.data?.sources;
  const [editing, setEditing] = useState(false);
  const [domains, setDomains] = useState("");
  const [repos, setRepos] = useState("");
  const [products, setProducts] = useState("");
  const onError = useGtmWriteError();
  const update = useUpdateFirstPartySources({ onSuccess: () => setEditing(false), onError });
  const edit = () => {
    setDomains((sources?.domains ?? []).join("\n"));
    setRepos((sources?.repos ?? []).join("\n"));
    setProducts((sources?.productNames ?? []).join("\n"));
    setEditing(true);
  };
  const empty = !sources || (sources.domains.length === 0 && sources.repos.length === 0 && sources.productNames.length === 0);

  return (
    <Card>
      <CardHeader
        title="First-party sources"
        description="Your own domains, repos and product names. A sourced fact's evidence must be on one of your domains or repos; a claim check treats a number said of any other name as someone else's."
        actions={
          editing ? (
            <div className="flex gap-2">
              <Button variant="secondary" size="sm" onClick={() => setEditing(false)} disabled={update.isPending}>
                Cancel
              </Button>
              <Button
                variant="primary"
                size="sm"
                loading={update.isPending}
                onClick={() =>
                  update.mutate({ orgId, expectedRevision: sources?.revision ?? 0, domains: splitList(domains), repos: splitList(repos), productNames: splitList(products) })
                }
              >
                Save
              </Button>
            </div>
          ) : (
            <Button variant="ghost" size="sm" leftIcon={<Pencil />} onClick={edit} disabled={!sourcesQ.isSuccess} aria-label="Edit first-party sources">
              Edit
            </Button>
          )
        }
      />
      <CardBody>
        {!editing && sources && <FirstPartySetBy sources={sources} />}
        {editing ? (
          <div className="grid gap-3 sm:grid-cols-3">
            <label className="block space-y-1.5 text-sm" htmlFor="gtm-first-party-domains">
              <span className="block font-medium text-ink">
                Domains <span className="font-normal text-ink-muted">(one per line; each covers its subdomains)</span>
              </span>
              <Textarea id="gtm-first-party-domains" value={domains} onChange={(e) => setDomains(e.target.value)} rows={4} placeholder="example.com" />
            </label>
            <label className="block space-y-1.5 text-sm" htmlFor="gtm-first-party-repos">
              <span className="block font-medium text-ink">
                Repos <span className="font-normal text-ink-muted">(one per line)</span>
              </span>
              <Textarea id="gtm-first-party-repos" value={repos} onChange={(e) => setRepos(e.target.value)} rows={4} placeholder="github.com/acme/" />
            </label>
            <label className="block space-y-1.5 text-sm" htmlFor="gtm-first-party-products">
              <span className="block font-medium text-ink">
                Product names <span className="font-normal text-ink-muted">(one per line)</span>
              </span>
              <Textarea id="gtm-first-party-products" value={products} onChange={(e) => setProducts(e.target.value)} rows={4} placeholder="Acme" />
            </label>
          </div>
        ) : sourcesQ.isError ? (
          <p className="text-sm text-ink-muted">Couldn't load the first-party sources.</p>
        ) : empty ? (
          <p className="text-sm text-ink-muted" data-testid="gtm-first-party-empty">
            None set. Until you or an agent set them, no fact can be sourced: the agent proposes unverified facts only.
          </p>
        ) : (
          <dl className="grid gap-x-6 gap-y-2 text-sm sm:grid-cols-[8rem_minmax(0,1fr)]" data-testid="gtm-first-party-sources">
            <dt className="text-ink-muted">Domains</dt>
            <dd className="flex flex-wrap gap-1.5">{sources.domains.length ? sources.domains.map((d) => <Tag key={d}>{d}</Tag>) : <span className="text-ink-muted">None</span>}</dd>
            <dt className="text-ink-muted">Repos</dt>
            <dd className="flex flex-wrap gap-1.5">{sources.repos.length ? sources.repos.map((r) => <Tag key={r}>{r}</Tag>) : <span className="text-ink-muted">None</span>}</dd>
            <dt className="text-ink-muted">Product names</dt>
            <dd className="flex flex-wrap gap-1.5">
              {sources.productNames.length ? sources.productNames.map((n) => <Tag key={n}>{n}</Tag>) : <span className="text-ink-muted">None: any name fails a claim check</span>}
            </dd>
          </dl>
        )}
      </CardBody>
    </Card>
  );
}

/** Verify a fact: a person vouches for it against its source, which the verification records. */
function VerifyDialog({ claim, onClose }: { claim: GtmClaim; onClose: () => void }) {
  const orgId = useGtmOrgId();
  const comparison = claim.category === GtmClaimCategory.COMPARISON;
  const [sourceUrl, setSourceUrl] = useState(claim.sourceUrl);
  const [sourceKind, setSourceKind] = useState<GtmClaimSourceKind>(
    comparison ? GtmClaimSourceKind.PRIMARY_THIRD_PARTY : claim.sourceKind || GtmClaimSourceKind.DOCS,
  );
  const onError = useGtmWriteError();
  const upsert = useUpsertClaim({ onSuccess: onClose, onError: (e) => (onClose(), onError(e)) });
  const kinds = comparison ? SOURCE_KINDS.filter((k) => k.value === GtmClaimSourceKind.PRIMARY_THIRD_PARTY) : SOURCE_KINDS;

  return (
    <PersonActionDialog
      open
      onClose={onClose}
      action="verify"
      subject={claim.text}
      busy={upsert.isPending}
      confirmDisabled={sourceUrl.trim() === ""}
      onConfirm={() =>
        upsert.mutate({ orgId, id: claim.id, expectedRevision: claim.revision, status: GtmClaimStatus.VERIFIED, sourceUrl: sourceUrl.trim(), sourceKind })
      }
    >
      <div className="space-y-3">
        <div>
          <label className="mb-1.5 block text-sm font-medium text-ink" htmlFor="gtm-verify-source">
            Source you checked it against
          </label>
          <Input id="gtm-verify-source" type="url" placeholder="https://" value={sourceUrl} onChange={(e) => setSourceUrl(e.target.value)} />
        </div>
        <div>
          <label className="mb-1.5 block text-sm font-medium text-ink" htmlFor="gtm-verify-kind">
            Kind of source
          </label>
          <Combobox
            id="gtm-verify-kind"
            options={kinds.map((k) => ({ value: String(k.value), label: k.label }))}
            value={String(sourceKind)}
            onChange={(v) => v && setSourceKind(Number(v) as GtmClaimSourceKind)}
          />
          {comparison && <p className="mt-1.5 text-xs text-ink-muted">A claim about another company needs a dated primary source of theirs.</p>}
        </div>
      </div>
    </PersonActionDialog>
  );
}

/** The business profile, read: what the strategy library's "Fits my business" goes by. */
function BusinessProfile({ positioning }: { positioning: GtmPositioning | undefined }) {
  const type = positioning?.businessType ?? GtmBusinessType.UNSPECIFIED;
  const models = positioning?.businessModels ?? [];
  return (
    <dl className="mt-4 grid gap-x-6 gap-y-2 text-sm sm:grid-cols-[8rem_minmax(0,1fr)]" data-testid="gtm-business-profile">
      <dt className="text-ink-muted">Business type</dt>
      <dd className="text-ink">{type === GtmBusinessType.UNSPECIFIED ? <span className="text-ink-muted">Not set</span> : businessTypeLabel(type)}</dd>
      <dt className="text-ink-muted">Business models</dt>
      <dd className="flex flex-wrap gap-1.5 text-ink">
        {models.length === 0 ? <span className="text-ink-muted">Not set</span> : models.map((m) => <Tag key={m}>{businessModelLabel(m)}</Tag>)}
      </dd>
    </dl>
  );
}

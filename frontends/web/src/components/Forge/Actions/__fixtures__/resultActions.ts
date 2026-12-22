// Copyright (c) 2026 Reliant Labs

/**
 * Three read actions of an invented shop, with the answers its app gives, for
 * the result view's tests and the dev preview.
 *
 * The schemas are written as forge's manifest writes them: properties keyed by
 * JSON name and titled with the proto name, enums and timestamps behind a
 * `$ref`, an `optional` scalar as `[type, "null"]`, int64 as a string, and
 * every key sorted (so field order is not the proto's). The answers are
 * protojson: a field at its default is absent, and a redacted one is cleared.
 */

type Schema = Record<string, unknown>;

/** Keys sorted at every depth, as the manifest and the control plane encode them. */
export function sorted<T>(value: T): T {
  if (Array.isArray(value)) return value.map(sorted) as T;
  if (!value || typeof value !== "object") return value;
  return Object.fromEntries(
    Object.entries(value)
      .sort(([a], [b]) => (a < b ? -1 : 1))
      .map(([key, child]) => [key, sorted(child)])
  ) as T;
}

const camel = (name: string) => name.replace(/_([a-z0-9])/g, (_, c: string) => c.toUpperCase());
const message = (title: string, fields: Record<string, Schema>): Schema => ({
  type: "object",
  title,
  additionalProperties: false,
  properties: Object.fromEntries(Object.entries(fields).map(([name, schema]) => [camel(name), { title: name, ...schema }])),
});
const ref = (def: string): Schema => ({ $ref: `#/$defs/${def}` });
const many = (def: string, over: Schema = {}): Schema => ({ type: "array", items: ref(def), ...over });
const optional = (schema: Schema): Schema => ({ ...schema, type: [schema.type, "null"] });

const STRING: Schema = { type: "string" };
const BOOL: Schema = { type: "boolean" };
const INT32: Schema = { type: "integer", format: "int32" };
const INT64: Schema = { type: "string", format: "int64" };
const TIME = ref("google.protobuf.Timestamp");
const REDACTED: Schema = { type: "string", "x-forge-redact": true };

const DEFS: Record<string, Schema> = {
  "google.protobuf.Timestamp": { type: "string", format: "date-time", description: "A point in time in RFC 3339 format.", examples: ["2023-01-15T01:30:15.01Z"] },
  "shop.v1.PlanTier": { type: "string", title: "PlanTier", enum: ["PLAN_TIER_UNSPECIFIED", "PLAN_TIER_FREE", "PLAN_TIER_STARTER", "PLAN_TIER_PRO"] },
  "shop.v1.SubscriptionStatus": {
    type: "string",
    title: "SubscriptionStatus",
    enum: ["SUBSCRIPTION_STATUS_UNSPECIFIED", "SUBSCRIPTION_STATUS_ACTIVE", "SUBSCRIPTION_STATUS_PAST_DUE", "SUBSCRIPTION_STATUS_TRIALING"],
  },
  "shop.v1.DeviceStatus": { type: "string", title: "DeviceStatus", enum: ["DEVICE_STATUS_UNSPECIFIED", "DEVICE_STATUS_ACTIVE", "DEVICE_STATUS_OFFLINE", "DEVICE_STATUS_FAILED"] },
  "shop.v1.VoucherKind": { type: "string", title: "VoucherKind", enum: ["VOUCHER_KIND_UNSPECIFIED", "VOUCHER_KIND_STORE_CREDIT", "VOUCHER_KIND_FREE_DAYS"] },
};

DEFS["shop.v1.CustomerRow"] = message("CustomerRow", {
  customer_id: STRING,
  email: STRING,
  name: STRING,
  default_store_id: STRING,
  default_store_name: STRING,
  store_count: INT32,
  plan_tier: ref("shop.v1.PlanTier"),
  subscription_status: ref("shop.v1.SubscriptionStatus"),
  wallet_balance_cents: INT64,
  devices_active: INT32,
  created_at: TIME,
  deleted_at: TIME,
  matched_by: STRING,
});
DEFS["shop.v1.Customer"] = message("Customer", { id: STRING, email: STRING, name: STRING, role: STRING, default_store_id: STRING, created_at: TIME, last_seen_at: TIME });
DEFS["shop.v1.Deletion"] = message("Deletion", { status: STRING, requested_at: TIME });
DEFS["shop.v1.Subscription"] = message("Subscription", {
  id: STRING,
  status: ref("shop.v1.SubscriptionStatus"),
  in_force: BOOL,
  source: STRING,
  plan_name: STRING,
  plan_tier: ref("shop.v1.PlanTier"),
  current_period_end: TIME,
  overage_enabled: BOOL,
  budget_cents: optional(INT64),
});
DEFS["shop.v1.Wallet"] = message("Wallet", { currency: STRING, balance_cents: INT64, welcome_credit_granted: BOOL });
DEFS["shop.v1.Limits"] = message("Limits", { override: ref("shop.v1.LimitsOverride") });
DEFS["shop.v1.LimitsOverride"] = message("LimitsOverride", { max_devices: INT32, reason: STRING, set_by: STRING });
DEFS["shop.v1.Grant"] = message("Grant", { id: STRING, minutes_granted: INT64, expires_at: TIME });
DEFS["shop.v1.Device"] = message("Device", { id: STRING, name: STRING, status: ref("shop.v1.DeviceStatus"), size: STRING, image: STRING, owner_id: STRING, created_at: TIME, last_active_at: TIME });
DEFS["shop.v1.Invoice"] = message("Invoice", { id: STRING, number: STRING, status: STRING, currency: STRING, total_cents: INT64, amount_paid_cents: INT64, created_at: TIME, hosted_url: REDACTED, pdf_url: REDACTED });
DEFS["shop.v1.Redemption"] = message("Redemption", { id: STRING, voucher_id: STRING, code: STRING, customer_email: STRING, redeemed_at: TIME, granted: BOOL });
DEFS["shop.v1.Store"] = message("Store", {
  id: STRING,
  name: STRING,
  slug: STRING,
  role: STRING,
  is_default: BOOL,
  owner_id: STRING,
  created_at: TIME,
  subscription: ref("shop.v1.Subscription"),
  wallet: ref("shop.v1.Wallet"),
  limits: ref("shop.v1.Limits"),
  grants: many("shop.v1.Grant"),
  devices: many("shop.v1.Device", { "x-forge-row-subject": "devices" }),
  invoices: many("shop.v1.Invoice"),
  invoices_unavailable: STRING,
  redemptions: many("shop.v1.Redemption"),
});
DEFS["shop.v1.Voucher"] = message("Voucher", {
  id: STRING,
  code: STRING,
  amount_cents: INT64,
  max_redemptions: optional(INT32),
  redemption_count: INT32,
  active: BOOL,
  expires_at: TIME,
  note: STRING,
  created_at: TIME,
  updated_at: TIME,
  kind: ref("shop.v1.VoucherKind"),
  free_days: INT64,
  max_redemptions_per_store: optional(INT32),
  batch_id: STRING,
});

const response = (title: string, fields: Record<string, Schema>): Schema => sorted({ ...message(title, fields), $defs: DEFS });
const request = (title: string, fields: Record<string, Schema>, required: string[] = []): Schema => sorted({ ...message(title, fields), ...(required.length ? { required } : {}), $defs: DEFS });

const DAY = 86_400_000;
const NOW = Date.UTC(2026, 11, 21, 15, 0);
const iso = (ms: number) => new Date(ms).toISOString().replace(".000", "");

const PEOPLE = [
  ["Priya Raman", "northwind"],
  ["Marcus Webb", "tidewater"],
  ["Lena Sato", "harbor"],
  ["Tomás Park", ""],
  ["Aiko Aziz", "meridian"],
  ["Daniel Reid", "lattice"],
  ["Fatima Okafor", "kestrel"],
  ["Jonas Klein", ""],
  ["Chloé Karimi", "fernhill"],
  ["Ravi Malik", "cobalt"],
  ["Sofia Farouk", "brightpath"],
  ["Kwame Álvarez", ""],
  ["Hannah Rossi", "northwind"],
  ["Mateo Petrov", "tidewater"],
  ["Yuki Halvorsen", "harbor"],
  ["Oliver Mori", ""],
] as const;

/** Customer `i`, the same on every run. */
function customer(i: number) {
  const [name, company] = PEOPLE[i % PEOPLE.length];
  const first = name.split(" ")[0].normalize("NFD").replace(/[^A-Za-z]/g, "").toLowerCase();
  const store = company || `${first}-sandbox`;
  const again = Math.floor(i / PEOPLE.length);
  const suffix = again ? String(again + 1) : "";
  const active = (i * 7) % 4;
  return {
    customerId: `usr_01JF${(4096 + i * 211).toString(36).toUpperCase()}`,
    email: company ? `${first}${suffix}@${company}.example` : `${first}${suffix}@mail.example`,
    name,
    defaultStoreId: `str_01JF${(9000 + i * 97).toString(36).toUpperCase()}`,
    defaultStoreName: store,
    storeCount: 1 + (i % 3),
    ...(company
      ? { planTier: i % 2 ? "PLAN_TIER_STARTER" : "PLAN_TIER_PRO", subscriptionStatus: i % 6 === 5 ? "SUBSCRIPTION_STATUS_PAST_DUE" : i % 6 === 2 ? "SUBSCRIPTION_STATUS_TRIALING" : "SUBSCRIPTION_STATUS_ACTIVE" }
      : { planTier: "PLAN_TIER_FREE" }),
    ...(i % 5 === 4 ? {} : { walletBalanceCents: String((i * 7919) % 48_000) }),
    ...(active ? { devicesActive: active } : {}),
    createdAt: iso(NOW - (i * 3.7 + 1) * DAY),
    matchedBy: "email_prefix",
  };
}

/** FindCustomers' pages: 25 rows, then the last 12. */
export const CUSTOMER_PAGES = [
  sorted({ customers: Array.from({ length: 25 }, (_, i) => customer(i)), nextPageToken: "page-2" }),
  sorted({ customers: Array.from({ length: 12 }, (_, i) => customer(25 + i)) }),
];

const device = (id: string, name: string, status: string, size: string, hoursAgo: number) => ({
  id,
  name,
  status: `DEVICE_STATUS_${status}`,
  size,
  image: "terminal:v3.2.1",
  ownerId: "usr_01JF7Q2M",
  createdAt: iso(NOW - 90 * DAY),
  lastActiveAt: iso(NOW - hoursAgo * 3_600_000),
});
const invoice = (prefix: string, n: number, cents: number, currency: string, open = false) => ({
  id: `in_${prefix.toLowerCase()}${n}`,
  number: `${prefix}-${String(n).padStart(4, "0")}`,
  status: open ? "open" : "paid",
  currency,
  totalCents: String(cents),
  ...(open ? {} : { amountPaidCents: String(cents) }),
  createdAt: iso(Date.UTC(2026, 12 - (5 - n), 1)),
});

export const CUSTOMER_ANSWER = sorted({
  user: { id: "usr_01JF7Q2M", email: "priya@northwind.example", name: "Priya Raman", role: "user", defaultStoreId: "str_01JF7Q2N", createdAt: iso(Date.UTC(2026, 2, 14, 9, 31)), lastSeenAt: iso(NOW - 3 * 3_600_000) },
  stores: [
    {
      id: "str_01JF7Q2N",
      name: "Northwind",
      slug: "northwind",
      role: "owner",
      isDefault: true,
      ownerId: "usr_01JF7Q2M",
      createdAt: iso(Date.UTC(2026, 2, 14, 9, 32)),
      subscription: {
        id: "sub_8Kq1",
        status: "SUBSCRIPTION_STATUS_ACTIVE",
        inForce: true,
        source: "card",
        planName: "Pro",
        planTier: "PLAN_TIER_PRO",
        currentPeriodEnd: iso(Date.UTC(2027, 0, 14)),
        overageEnabled: true,
        budgetCents: "50000",
      },
      wallet: { currency: "usd", balanceCents: "18450", welcomeCreditGranted: true },
      limits: { override: { maxDevices: 25, reason: "Seasonal pop-up stores", setBy: "ana@shop.example" } },
      devices: [device("dev_8f2k1x", "till-1", "ACTIVE", "standard", 0.2), device("dev_3qv9zt", "till-2", "OFFLINE", "standard", 26), device("dev_7m0cwe", "kiosk", "ACTIVE", "large", 0.1)],
      invoices: [invoice("NWL", 4, 4900, "usd", true), invoice("NWL", 3, 6037, "usd"), invoice("NWL", 2, 7174, "usd"), invoice("NWL", 1, 8311, "usd")],
      redemptions: [
        { id: "red_1", voucherId: "vch_1177", code: "LAUNCH-50", customerEmail: "priya@northwind.example", redeemedAt: iso(Date.UTC(2026, 2, 14, 9, 40)), granted: true },
        { id: "red_2", voucherId: "vch_11yc", code: "FREE-MONTH", customerEmail: "marcus@northwind.example", redeemedAt: iso(Date.UTC(2026, 5, 2, 17, 12)), granted: true },
      ],
    },
    {
      id: "str_01JK3V8R",
      name: "Priya's sandbox",
      slug: "priya-sandbox",
      role: "owner",
      ownerId: "usr_01JF7Q2M",
      createdAt: iso(Date.UTC(2026, 6, 3, 11, 0)),
      subscription: {
        id: "sub_9Zt4",
        status: "SUBSCRIPTION_STATUS_PAST_DUE",
        source: "card",
        planName: "Starter",
        planTier: "PLAN_TIER_STARTER",
        currentPeriodEnd: iso(Date.UTC(2026, 11, 28)),
      },
      wallet: { currency: "eur", balanceCents: "120", welcomeCreditGranted: true },
      limits: {},
      devices: [device("dev_k2p8vn", "test-till", "FAILED", "small", 96)],
      invoicesUnavailable: "the payment provider did not answer",
    },
  ],
});

type Voucher = [code: string, kind: "STORE_CREDIT" | "FREE_DAYS", amount: number, max: number | null, count: number, active: boolean, expiresIn: number | null, note: string, createdAgo: number];
const VOUCHERS: Voucher[] = [
  ["LAUNCH-50", "STORE_CREDIT", 5000, 500, 412, false, -40, "Launch week promo (closed)", 290],
  ["FREE-MONTH", "FREE_DAYS", 30, null, 1288, true, null, "Default trial for sign-ups from the docs", 260],
  ["HOLIDAY-20", "STORE_CREDIT", 2000, 1000, 233, true, 11, "December campaign, newsletter #31", 20],
  ["PARTNER-Q1", "STORE_CREDIT", 25000, 150, 61, true, 70, "Partner perk", 34],
  ["GOODWILL", "STORE_CREDIT", 1500, null, 18, true, null, "Goodwill for the October outage", 51],
  ["FAIR-2026", "FREE_DAYS", 60, 400, 97, true, 25, "Trade fair booth cards", 38],
  ["EDU-SPRING", "FREE_DAYS", 120, 300, 144, true, 98, "University course pilot", 73],
  ["REFERRAL-Q4", "STORE_CREDIT", 2500, 600, 377, true, 10, "Q4 referral programme", 81],
];

export const VOUCHERS_ANSWER = sorted({
  vouchers: VOUCHERS.map(([code, kind, amount, max, count, active, expiresIn, note, createdAgo], i) => ({
    id: `vch_${(48_211 + i * 977).toString(36)}`,
    code,
    kind: `VOUCHER_KIND_${kind}`,
    ...(kind === "STORE_CREDIT" ? { amountCents: String(amount) } : { freeDays: String(amount) }),
    ...(max === null ? {} : { maxRedemptions: max }),
    redemptionCount: count,
    ...(active ? { active } : {}),
    ...(expiresIn === null ? {} : { expiresAt: iso(NOW + expiresIn * DAY) }),
    note,
    createdAt: iso(NOW - createdAgo * DAY),
    updatedAt: iso(NOW - Math.min(createdAgo, 3 + i) * DAY),
    maxRedemptionsPerStore: 1,
  })),
});

const SERVICE = "customers.v1.CustomerAdminService";

/** The three actions, as FakeAction and the preview's action take them: schemas parsed, for a test to vary. */
export const FIND_CUSTOMERS = {
  service: SERVICE,
  method: "FindCustomers",
  procedure: `/${SERVICE}/FindCustomers`,
  label: "Find customers",
  help: "Finds customers by email prefix, id or store, newest first.",
  mutating: false,
  requestSchema: request("FindCustomersRequest", {
    query: { ...STRING, description: "An email prefix, a customer id or a store's slug." },
    include_deleted: BOOL,
    page_size: optional({ ...INT32, description: "Rows per page: 25 by default, at most 200." }),
    page_token: optional(STRING),
  }),
  hiddenFields: ["page_token"],
  responseSchema: response("FindCustomersResponse", { customers: many("shop.v1.CustomerRow"), next_page_token: STRING }),
};

export const LOOK_UP_CUSTOMER = {
  service: SERVICE,
  method: "LookUpCustomer",
  procedure: `/${SERVICE}/LookUpCustomer`,
  label: "Look up customer",
  help: "One customer: the user, and each of their stores with its plan, wallet, devices and invoices.",
  mutating: false,
  requestSchema: request("LookUpCustomerRequest", { customer_id: { ...STRING, description: "The customer's id." } }),
  responseSchema: response("LookUpCustomerResponse", { user: ref("shop.v1.Customer"), stores: many("shop.v1.Store"), deletion: ref("shop.v1.Deletion") }),
};

export const LIST_VOUCHERS = {
  service: SERVICE,
  method: "ListVouchers",
  procedure: `/${SERVICE}/ListVouchers`,
  label: "List vouchers",
  help: "Every voucher issued, with how often it was redeemed.",
  mutating: false,
  requestSchema: request("ListVouchersRequest", {}),
  responseSchema: response("ListVouchersResponse", { vouchers: many("shop.v1.Voucher") }),
};

/** A mutation with a timestamp to pick. */
export const ISSUE_VOUCHER = {
  service: SERVICE,
  method: "IssueVoucher",
  procedure: `/${SERVICE}/IssueVoucher`,
  label: "Issue voucher",
  help: "Issues a voucher code.",
  mutating: true,
  requestSchema: request(
    "IssueVoucherRequest",
    { code: STRING, amount_cents: { ...INT64, description: "The credit, in cents." }, expires_at: { ...TIME, description: "Unset = never expires." }, note: STRING },
    ["code"]
  ),
  responseSchema: response("IssueVoucherResponse", { voucher: ref("shop.v1.Voucher") }),
};

/** Actions on a device, offered on each row of LookUpCustomer's devices. */
export const RESTART_DEVICE = {
  service: SERVICE,
  method: "RestartDevice",
  procedure: `/${SERVICE}/RestartDevice`,
  label: "Restart device",
  help: "Restarts the device. A sale in progress is kept.",
  mutating: true,
  subject: "devices",
  fromRow: { device_id: "id" },
  hiddenFields: ["device_id"],
  requestSchema: request("RestartDeviceRequest", { device_id: STRING, message: { ...STRING, description: "Shown on the device before it restarts." } }, ["deviceId"]),
  responseSchema: response("RestartDeviceResponse", { device: ref("shop.v1.Device") }),
};

export const DELETE_DEVICE = {
  service: SERVICE,
  method: "DeleteDevice",
  procedure: `/${SERVICE}/DeleteDevice`,
  label: "Delete device",
  help: "Unpairs the device and deletes its data. This cannot be undone.",
  mutating: true,
  dangerous: true,
  requiresApproval: true,
  approvalsRequired: 1,
  subject: "devices",
  fromRow: { device_id: "id" },
  hiddenFields: ["device_id"],
  requestSchema: request("DeleteDeviceRequest", { device_id: STRING }, ["deviceId"]),
  responseSchema: response("DeleteDeviceResponse", {}),
};

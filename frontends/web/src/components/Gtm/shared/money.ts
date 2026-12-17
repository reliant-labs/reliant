// Copyright (c) 2026 Reliant Labs

/**
 * Money in minor units (cents for USD, yen for JPY): the ads' caps and spend
 * travel as int64 minor units of an ISO 4217 currency. The exponent is the
 * currency's own (Intl's maximumFractionDigits), never assumed to be 2.
 */

/** The currency's minor-unit exponent: 2 for USD, 0 for JPY. 2 for a code Intl does not know. */
export function currencyExponent(currency: string): number {
  try {
    return new Intl.NumberFormat("en", { style: "currency", currency }).resolvedOptions().maximumFractionDigits ?? 2;
  } catch {
    return 2;
  }
}

/** Minor units as money: "$12.50", "¥1,200". An unknown code prints the number and the code. */
export function formatMinor(minor: bigint | number, currency: string): string {
  const exp = currencyExponent(currency);
  const major = Number(minor) / 10 ** exp;
  try {
    return new Intl.NumberFormat(undefined, { style: "currency", currency }).format(major);
  } catch {
    return `${major.toFixed(exp)} ${currency}`.trim();
  }
}

/** A major-unit amount a person typed ("12.5") as minor units (1250n for USD); null when it is not a non-negative number. */
export function majorToMinor(text: string, currency: string): bigint | null {
  const t = text.trim().replace(/,/g, "");
  if (!/^\d+(\.\d+)?$/.test(t)) return null;
  const exp = currencyExponent(currency);
  const [whole, frac = ""] = t.split(".");
  if (frac.length > exp && /[1-9]/.test(frac.slice(exp))) return null;
  return BigInt(whole) * 10n ** BigInt(exp) + BigInt((frac.slice(0, exp) || "0").padEnd(exp, "0") || "0");
}

/** Minor units as the major-unit text a form shows ("12.50"). */
export function minorToMajorText(minor: bigint, currency: string): string {
  const exp = currencyExponent(currency);
  if (exp === 0) return minor.toString();
  const s = minor.toString().padStart(exp + 1, "0");
  return `${s.slice(0, -exp)}.${s.slice(-exp)}`;
}

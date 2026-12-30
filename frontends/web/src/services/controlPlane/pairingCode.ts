/**
 * The import-free half of device pairing (pairing.ts): a pairing code's shape
 * and the error a lookup or an answer throws, with no imports.
 */

export class PairingError extends Error {
  /** 404: nothing is waiting with that code. */
  readonly notFound: boolean;

  /** The account needs an email first; the code can be answered again. */
  readonly accountRequired: boolean;

  constructor(message: string, notFound = false, accountRequired = false) {
    super(message);
    this.name = "PairingError";
    this.notFound = notFound;
    this.accountRequired = accountRequired;
  }
}

/** The 8 letters of a code, whatever the person typed around them. */
export function normalizePairingCode(typed: string): string {
  return typed.toUpperCase().replace(/[^A-Z]/g, "");
}

/** "bdfghjkl" → "BDFG-HJKL"; shorter input is returned normalized. */
export function formatPairingCode(typed: string): string {
  const code = normalizePairingCode(typed);
  return code.length === 8 ? `${code.slice(0, 4)}-${code.slice(4)}` : code;
}

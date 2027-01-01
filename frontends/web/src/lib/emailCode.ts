/** Digits in an emailed verification code. */
export const EMAIL_CODE_LENGTH = 6

/**
 * The code in whatever was typed or pasted: "123 456", "123-456" and a copied
 * line with the code in it all work.
 *
 * An input using this must NOT set `maxLength`: the browser cuts a paste to
 * that length before onChange sees it, so "123 456" arrives as "123 45" and
 * the last digit is lost.
 */
export const emailCodeFrom = (text: string): string => text.replace(/\D/g, '').slice(0, EMAIL_CODE_LENGTH)

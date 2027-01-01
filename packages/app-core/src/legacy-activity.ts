/** Recognize the legacy, untyped spawn completion notice used in activity folds. */
export function isLegacySpawnCompletion(text: string): boolean {
  return /^spawn "(?:[^"\\\n]|\\.)*" completed$/.test(text);
}

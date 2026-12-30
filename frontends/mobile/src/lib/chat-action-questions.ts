export type QuestionItem = {
  question: string;
  options: { label: string; description: string }[];
  allowMultiple: boolean;
};
export type QuestionForm = { task: boolean; items: QuestionItem[] };
export type Answer = { question: string; selected: string[]; freetext?: string };

/** Parse the normalized ask_user row, including older and double-encoded metadata. */
export function parseQuestion(metadata?: string): QuestionForm | null {
  try {
    const data = JSON.parse(metadata ?? "null");
    if (!data || data.type !== "ask_user") return null;
    let inner: { questions?: unknown; task?: boolean } | null = null;
    if (typeof data.input === "string") {
      try {
        inner = JSON.parse(data.input);
      } catch {
        /* A valid top-level question can still be shown. */
      }
    }
    let raw = data.questions ?? inner?.questions;
    if (typeof raw === "string") raw = JSON.parse(raw);
    if (!Array.isArray(raw) || !raw.length) return null;
    const task = data.task === true || inner?.task === true;
    const items: QuestionItem[] = [];
    for (const item of raw) {
      if (!item || typeof item.question !== "string" || !item.question.trim()) return null;
      if (item.options != null && !Array.isArray(item.options)) return null;
      const options = (item.options ?? []).map((option: unknown) => {
        if (
          !option ||
          typeof option !== "object" ||
          typeof (option as { label?: unknown }).label !== "string"
        )
          throw new Error("Invalid option");
        const value = option as { label: string; description?: unknown };
        return {
          label: value.label,
          description: typeof value.description === "string" ? value.description : "",
        };
      });
      items.push({ question: item.question, options, allowMultiple: item.allow_multiple === true });
    }
    return { task, items };
  } catch {
    return null;
  }
}

export function completeAnswers(form: QuestionForm, answers: Answer[]): boolean {
  return form.items.every((_, i) => {
    const answer = answers[i];
    return (
      !!answer &&
      (form.task
        ? answer.selected.length === 1
        : answer.selected.length > 0 || !!answer.freetext?.trim())
    );
  });
}

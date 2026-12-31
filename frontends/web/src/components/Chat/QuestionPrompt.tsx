import { useState, useCallback, useRef, useEffect } from "react";
import { Check, Send, MessageSquare, ChevronRight } from "lucide-react";
import { cn } from "../../lib/utils";
import { SafeMarkdown } from "./SafeMarkdown";

interface QuestionOption {
  label: string;
  description: string;
  preview?: string;
}

export interface QuestionItem {
  question: string;
  options: QuestionOption[];
  allowMultiple: boolean;
}

export interface QuestionAnswer {
  question: string;
  selected: string[];
  freetext?: string;
}

export interface QuestionPromptProps {
  questions: QuestionItem[];
  /**
   * The form locks when it submits. A promise that rejects unlocks it, with
   * what the person chose and typed still there.
   */
  onSubmit: (answers: { answers: QuestionAnswer[] }) => void | Promise<void>;
  /**
   * Rendered inside a page that already scrolls (the transcript's
   * AskUserCard, an Inbox row) rather than above the composer. The form then
   * takes its natural height: a 40vh scroller nested in a scrolling page traps
   * a finger's scroll on a phone, and hides the Submit button below the fold
   * of the inner box.
   */
  inline?: boolean;
}

export function QuestionPrompt({ questions, onSubmit, inline = false }: QuestionPromptProps) {
  const totalSteps = questions.length;
  const isMultiStep = totalSteps > 1;

  const [currentStep, setCurrentStep] = useState(0);
  const [answers, setAnswers] = useState<QuestionAnswer[]>(() =>
    questions.map((q) => ({ question: q.question, selected: [], freetext: undefined }))
  );
  const [isOtherActive, setIsOtherActive] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const freetextRef = useRef<HTMLTextAreaElement>(null);

  const current = questions[currentStep];
  const currentAnswer = answers[currentStep];
  const selected = new Set(currentAnswer.selected);
  const freetext = currentAnswer.freetext ?? "";
  const hasOptions = current.options.length > 0;
  const isLastStep = currentStep === totalSteps - 1;

  const setCurrentAnswer = useCallback(
    (updater: (prev: QuestionAnswer) => QuestionAnswer) => {
      setAnswers((prev) => {
        const next = [...prev];
        next[currentStep] = updater(next[currentStep]);
        return next;
      });
    },
    [currentStep]
  );

  const toggleOption = useCallback(
    (label: string) => {
      setCurrentAnswer((prev) => {
        const s = new Set(prev.selected);
        if (s.has(label)) {
          s.delete(label);
        } else {
          if (!current.allowMultiple) {
            s.clear();
          }
          s.add(label);
        }
        return { ...prev, selected: Array.from(s) };
      });
      if (!current.allowMultiple) {
        // Clear freetext when selecting a predefined option in single-select
        setIsOtherActive(false);
        setCurrentAnswer((prev) => ({ ...prev, freetext: undefined }));
      }
    },
    [current.allowMultiple, setCurrentAnswer]
  );

  const setFreetext = useCallback(
    (value: string) => {
      setCurrentAnswer((prev) => ({ ...prev, freetext: value }));
    },
    [setCurrentAnswer]
  );

  const canAdvance =
    !submitting &&
    (selected.size > 0 || (isOtherActive && freetext.trim().length > 0));

  const handleNext = useCallback(() => {
    if (!canAdvance) return;
    setCurrentStep((s) => s + 1);
    // Reset "Other" state for next question
    setIsOtherActive(false);
  }, [canAdvance]);

  const handleBack = useCallback(() => {
    setCurrentStep((s) => Math.max(0, s - 1));
    setIsOtherActive(false);
  }, []);

  const handleSubmit = useCallback(() => {
    if (!canAdvance) return;
    setSubmitting(true);
    // Finalize the current answer's freetext
    const finalAnswers = answers.map((a) => {
      const ans: QuestionAnswer = {
        question: a.question,
        selected: a.selected,
      };
      if (a.freetext?.trim()) {
        ans.freetext = a.freetext.trim();
      }
      return ans;
    });
    void Promise.resolve(onSubmit({ answers: finalAnswers })).catch(() => setSubmitting(false));
  }, [canAdvance, answers, onSubmit]);

  const handleFreetextKeyDown = useCallback(
    (e: React.KeyboardEvent) => {
      if (e.key === "Enter" && !e.shiftKey) {
        e.preventDefault();
        if (isLastStep) {
          handleSubmit();
        } else {
          handleNext();
        }
      }
    },
    [isLastStep, handleSubmit, handleNext]
  );

  // Restore "Other" active state when navigating back
  useEffect(() => {
    setIsOtherActive(!!currentAnswer.freetext);
  }, [currentStep]); // eslint-disable-line react-hooks/exhaustive-deps

  return (
    <div className={cn(inline ? "" : "px-2 py-3", !inline && "max-h-[40vh] overflow-y-auto overscroll-contain")}>
      {/* Step indicator (multi-question only) */}
      {isMultiStep && (
        <div className="flex items-center gap-1.5 mb-2">
          {questions.map((_, i) => (
            <span
              key={i}
              className={cn(
                "w-1.5 h-1.5 rounded-full transition-colors",
                i === currentStep
                  ? "bg-primary"
                  : i < currentStep
                    ? "bg-primary/40"
                    : "bg-muted-foreground/25"
              )}
            />
          ))}
          <span className="text-meta tabular-nums text-muted-foreground ml-1.5">
            {currentStep + 1} / {totalSteps}
          </span>
        </div>
      )}

      {/* Question text */}
      <div className="text-ui font-medium text-foreground mb-3 leading-relaxed break-words">
        <SafeMarkdown text={current.question} />
      </div>

      <div>
        {/* Options + Other + Navigation */}
        <div className="flex flex-col gap-2 min-w-0 w-full">
          {/* Option buttons */}
          {hasOptions &&
            current.options.map((option) => {
              const isSelected = selected.has(option.label);
              // A div, not a <button>: an option's text may hold a link, and a
              // link inside a button is invalid HTML. The role, the tab stop
              // and Enter/Space give it a button's behaviour.
              return (
                <div
                  key={option.label}
                  tabIndex={0}
                  onClick={() => toggleOption(option.label)}
                  onKeyDown={(e) => {
                    // Only the option's own keys: Enter on a link inside it
                    // opens the link.
                    if (e.target !== e.currentTarget) return;
                    if (e.key === "Enter" || e.key === " ") {
                      e.preventDefault();
                      toggleOption(option.label);
                    }
                  }}
                  className={cn(
                    "group flex items-start gap-3 w-full text-left rounded-lg px-3 py-2.5",
                    "touch:min-h-[44px] touch:py-2.5",
                    "border transition-colors duration-150 cursor-pointer",
                    "focus:outline-none focus:ring-2 focus:ring-ring focus:ring-offset-1 focus:ring-offset-background",
                    isSelected
                      ? "border-ring"
                      : "border-border hover:bg-foreground/[0.03]"
                  )}
                  aria-pressed={isSelected}
                  role={current.allowMultiple ? "checkbox" : "radio"}
                  aria-checked={isSelected}
                >
                  {/* Selection indicator */}
                  <span
                    className={cn(
                      "flex-shrink-0 mt-0.5 flex items-center justify-center rounded",
                      "w-4 h-4 border transition-colors duration-150",
                      current.allowMultiple ? "rounded-[3px]" : "rounded-full",
                      isSelected
                        ? "bg-primary border-primary text-primary-foreground"
                        : "border-muted-foreground/40 group-hover:border-muted-foreground/60"
                    )}
                  >
                    {isSelected && <Check className="w-2.5 h-2.5" strokeWidth={3} />}
                  </span>

                  {/* Label + Description */}
                  <div className="min-w-0 flex-1">
                    <span className={cn(
                      "text-ui block",
                      isSelected ? "text-foreground" : "text-foreground/80"
                    )}>
                      <SafeMarkdown text={option.label} inline />
                    </span>
                    {option.description && (
                      <div className="text-ui text-muted-foreground leading-relaxed mt-0.5 break-words">
                        <SafeMarkdown text={option.description} />
                      </div>
                    )}
                    {/* The exact text the option stands for (a prompt, a
                        diff): shown whole and as written, never as markdown,
                        since choosing it may run it. No scroller of its own,
                        for the reason `inline` gives. */}
                    {option.preview && (
                      <div
                        data-testid="question-option-preview"
                        className="mt-1.5 rounded-md border border-border/60 bg-background px-2.5 py-2 font-mono text-code text-foreground/90 whitespace-pre-wrap break-words"
                      >
                        {option.preview}
                      </div>
                    )}
                  </div>
                </div>
              );
            })}

          {/* Freetext input — always visible, acts as "Other" */}
          <textarea
            ref={freetextRef}
            value={freetext}
            onChange={(e) => {
              setFreetext(e.target.value);
              // Typing activates freetext mode
              if (e.target.value && !isOtherActive) {
                setIsOtherActive(true);
                if (!current.allowMultiple) {
                  setCurrentAnswer((a) => ({ ...a, selected: [] }));
                }
              }
              // Clearing text deactivates it
              if (!e.target.value) {
                setIsOtherActive(false);
              }
            }}
            onKeyDown={handleFreetextKeyDown}
            placeholder="Or type your own answer..."
            rows={1}
            className={cn(
              "w-full rounded-lg border bg-background px-3 py-2.5 text-ui",
              "touch:min-h-[44px]",
              "placeholder:text-muted-foreground/50",
              "focus:outline-none focus:border-ring focus-visible:ring-2 focus-visible:ring-ring",
              "resize-none transition-colors",
              isOtherActive
                ? "border-ring"
                : "border-border"
            )}
          />

          {/* Navigation buttons */}
          <div className="flex items-center justify-between pt-1">
            <div>
              {isMultiStep && currentStep > 0 && (
                <button
                  type="button"
                  onClick={handleBack}
                  className={cn(
                    "text-ui text-muted-foreground hover:text-foreground",
                    "transition-colors cursor-pointer",
                    "touch-target inline-flex items-center touch:px-2 touch:text-sm"
                  )}
                >
                  &larr; Back
                </button>
              )}
            </div>
            <button
              type="button"
              onClick={isLastStep ? handleSubmit : handleNext}
              disabled={!canAdvance}
              className={cn(
                "inline-flex h-9 items-center gap-1.5 rounded-lg px-4 text-ui font-medium",
                "touch:min-h-[44px] touch:px-5 touch:text-sm",
                "transition-all duration-150",
                "focus:outline-none focus:ring-2 focus:ring-ring focus:ring-offset-1 focus:ring-offset-background",
                canAdvance
                  ? "bg-primary text-primary-foreground hover:bg-primary/90 cursor-pointer"
                  : "border border-border text-muted-foreground cursor-not-allowed opacity-60"
              )}
            >
              {submitting ? (
                <MessageSquare className="w-3.5 h-3.5 animate-pulse" />
              ) : isLastStep ? (
                <Send className="w-3.5 h-3.5" />
              ) : (
                <ChevronRight className="w-3.5 h-3.5" />
              )}
              {submitting ? "Submitting..." : isLastStep ? "Submit" : "Next"}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
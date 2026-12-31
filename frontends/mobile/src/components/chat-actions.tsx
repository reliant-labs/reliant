import { useRef, useState, type ReactNode } from "react";
import { Linking, Pressable, ScrollView, StyleSheet, Text, TextInput, View } from "react-native";

import type { Approval } from "../gen/reliant/v1/approval_pb";
import { QuestionService } from "../gen/reliant/v1/question_pb";
import { chatWebUrl } from "../lib/chat-action-link";
import {
  completeAnswers,
  parseQuestion,
  type Answer,
  type QuestionForm,
} from "../lib/chat-action-questions";
import type { openConversation } from "../lib/chats";
import { connectClient } from "../lib/connect";
import type { ReviewFocus } from "../lib/inbox-item";
import { usePalette } from "../lib/theme";
import { AgentMarkdown } from "./agent-markdown";
import { ChatSheet } from "./chat-sheet";
import { NativeIcon } from "./native-icon";

const questions = connectClient(QuestionService);
type State = ReturnType<ReturnType<typeof openConversation>["getState"]>;
type Submission = "sending" | "sent" | "failed";

/** The browser must establish its own session; no native credential is passed to it. */
export function ChatActions({
  chatId,
  state,
  pendingApprovals,
  review,
  webBaseUrl,
  onQuestionAnswered,
  compact = false,
  readOnly = false,
}: {
  chatId: string;
  state: State;
  pendingApprovals?: Approval[];
  review?: { focus: ReviewFocus };
  webBaseUrl?: string;
  onQuestionAnswered?: () => void;
  compact?: boolean;
  readOnly?: boolean;
}) {
  const colors = usePalette();
  const [linkError, setLinkError] = useState(false);
  const [display, setDisplay] = useState({ review, expanded: !!review });
  const [page, setPage] = useState(0);
  const [drafts, setDrafts] = useState<Record<string, Answer[]>>({});
  const [submissions, setSubmissions] = useState<Record<string, Submission>>({});
  const requestStates = useRef(new Map<string, Submission>());
  // A new Inbox selection opens the panel without remounting this chat,
  // even when it targets the same conversation and the data arrives later.
  if (display.review !== review) {
    setDisplay({ review, expanded: !!review });
    setPage(0);
  }
  const { expanded } = display;
  const focused = review?.focus;
  const webUrl = chatWebUrl(webBaseUrl, chatId);
  const pending = [
    ...state.pendingQuestions,
    ...state.asyncQuestions.filter((q) => q.status === "pending"),
  ];
  const approvals = pendingApprovals ?? state.approvals.filter((a) => a.status === "pending");
  const cards = [
    ...pending.map((question) => ({
      kind: "question" as const,
      id: question.question_id,
      question,
    })),
    ...approvals.map((approval) => ({ kind: "approval" as const, id: approval.id, approval })),
  ];
  if (focused?.id) {
    const index = cards.findIndex((card) => card.kind === focused.kind && card.id === focused.id);
    if (index > 0) cards.unshift(...cards.splice(index, 1));
  }
  if (!pending.length && !approvals.length) return null;
  const summary = [
    pending.length ? `${pending.length} ${pending.length === 1 ? "question" : "questions"}` : "",
    approvals.length
      ? `${approvals.length} ${approvals.length === 1 ? "approval" : "approvals"}`
      : "",
  ]
    .filter(Boolean)
    .join(" · ");
  const currentPage = Math.min(page, cards.length - 1);
  function setSubmission(key: string, next: Submission) {
    requestStates.current.set(key, next);
    setSubmissions((current) => ({ ...current, [key]: next }));
  }
  async function answerQuestion(key: string, id: string, answers: Answer[]) {
    const status = requestStates.current.get(key);
    if (readOnly || status === "sending" || status === "sent") return;
    setSubmission(key, "sending");
    try {
      const { success } = await questions.resolveQuestion({
        questionId: id,
        action: "reply",
        responseData: JSON.stringify({
          answers: answers.map((answer) => ({
            question: answer.question,
            selected: answer.selected,
            ...(answer.freetext?.trim() ? { freetext: answer.freetext.trim() } : {}),
          })),
        }),
      });
      if (!success) throw new Error("Question not resolved");
      setSubmission(key, "sent");
    } catch {
      setSubmission(key, "failed");
      return;
    }
    onQuestionAnswered?.();
  }
  const close = () => setDisplay((value) => ({ ...value, expanded: false }));
  const wrapPanel = (children: ReactNode) =>
    compact ? (
      <ChatSheet
        visible={expanded}
        onClose={close}
        title="Needs your attention"
        testID="chat-actions-sheet"
        rightAction={
          <Pressable
            accessibilityRole="button"
            accessibilityLabel="Close review"
            onPress={close}
            style={styles.navButton}
          >
            <Text style={[styles.reviewLabel, { color: colors.action }]}>Close</Text>
          </Pressable>
        }
      >
        {children}
      </ChatSheet>
    ) : (
      <ScrollView style={styles.panel} keyboardShouldPersistTaps="handled" nestedScrollEnabled>
        {children}
      </ScrollView>
    );
  return (
    <View style={[styles.list, !compact && styles.inlineList]}>
      {compact ? (
        <Pressable
          accessibilityRole="button"
          accessibilityLabel={`Review pending items: ${summary}`}
          accessibilityState={{ expanded }}
          onPress={() => setDisplay((value) => ({ ...value, expanded: !value.expanded }))}
          style={[styles.summary, { backgroundColor: colors.attentionSurface }]}
        >
          <NativeIcon name="exclamationmark.circle" size={17} color={colors.attention} />
          <Text style={[styles.summaryText, { color: colors.ink }]}>{summary}</Text>
          <Text style={[styles.reviewLabel, { color: colors.attention }]}>Review</Text>
          <NativeIcon
            name={expanded ? "chevron.up" : "chevron.right"}
            size={12}
            color={colors.attention}
          />
        </Pressable>
      ) : null}
      {!compact || expanded
        ? wrapPanel(
            <>
              {compact && cards.length > 1 ? (
                <View style={styles.navigation}>
                  <Pressable
                    accessibilityRole="button"
                    accessibilityLabel="Previous item"
                    style={styles.navButton}
                    disabled={currentPage === 0}
                    onPress={() => setPage(currentPage - 1)}
                  >
                    <Text style={{ color: currentPage === 0 ? colors.quiet : colors.action }}>
                      Back
                    </Text>
                  </Pressable>
                  <Text style={{ color: colors.quiet }}>
                    {currentPage + 1} of {cards.length}
                  </Text>
                  <Pressable
                    accessibilityRole="button"
                    accessibilityLabel="Next item"
                    style={styles.navButton}
                    disabled={currentPage === cards.length - 1}
                    onPress={() => setPage(currentPage + 1)}
                  >
                    <Text
                      style={{
                        color: currentPage === cards.length - 1 ? colors.quiet : colors.action,
                      }}
                    >
                      Next
                    </Text>
                  </Pressable>
                </View>
              ) : null}
              {(compact ? [cards[currentPage]] : cards).map((card) => {
                if (card.kind === "question") {
                  const q = card.question;
                  if (readOnly)
                    return (
                      <View
                        key={`question:${card.id}`}
                        style={[styles.card, { borderColor: colors.border }]}
                      >
                        <Text style={{ color: colors.ink }}>
                          A question needs your attention. Open this chat on the web to answer it.
                        </Text>
                        {webUrl ? (
                          <Pressable
                            accessibilityRole="button"
                            onPress={() => {
                              setLinkError(false);
                              void Linking.openURL(webUrl).catch(() => setLinkError(true));
                            }}
                          >
                            <Text style={{ color: colors.action }}>Open chat in browser</Text>
                          </Pressable>
                        ) : null}
                        {linkError ? (
                          <Text accessibilityRole="alert" style={{ color: colors.danger }}>
                            Could not open the browser.
                          </Text>
                        ) : null}
                      </View>
                    );
                  const draftKey = JSON.stringify([chatId, q.question_id, q.metadata]);
                  const requestKey = JSON.stringify([chatId, q.question_id]);
                  const form = parseQuestion(q.metadata);
                  return form ? (
                    <QuestionFormCard
                      key={draftKey}
                      form={form}
                      asyncQuestion={!!q.async}
                      draft={drafts[draftKey]}
                      submission={submissions[requestKey]}
                      onDraft={(answers) =>
                        setDrafts((current) => ({ ...current, [draftKey]: answers }))
                      }
                      onSubmit={(answers) =>
                        void answerQuestion(requestKey, q.question_id, answers)
                      }
                    />
                  ) : (
                    <UnrecognizedQuestion key={requestKey} />
                  );
                }
                const { approval } = card;
                const body =
                  "body_markdown" in approval
                    ? approval.body_markdown
                    : "bodyMarkdown" in approval
                      ? approval.bodyMarkdown
                      : undefined;
                return (
                  <View
                    key={`approval:${approval.id}`}
                    style={[
                      styles.card,
                      { borderColor: colors.border, backgroundColor: colors.surface },
                    ]}
                  >
                    <Text style={[styles.heading, { color: colors.ink }]}>
                      {approval.title || "Approval needed"}
                    </Text>
                    {approval.description ? (
                      <Text style={{ color: colors.ink }}>{approval.description}</Text>
                    ) : null}
                    {body ? (
                      <Text selectable style={{ color: colors.ink }}>
                        {body}
                      </Text>
                    ) : null}
                    <Text style={{ color: colors.quiet }}>
                      Decide this approval on the web. You may need to sign in.
                    </Text>
                    {webUrl ? (
                      <Pressable
                        accessibilityRole="button"
                        style={styles.browserAction}
                        onPress={() => {
                          setLinkError(false);
                          void Linking.openURL(webUrl).catch(() => setLinkError(true));
                        }}
                      >
                        <Text style={{ color: colors.action }}>Open chat in browser</Text>
                      </Pressable>
                    ) : null}
                    {linkError ? (
                      <Text accessibilityRole="alert" style={{ color: colors.danger }}>
                        Could not open the browser. Open this chat in Reliant on the web instead.
                      </Text>
                    ) : null}
                  </View>
                );
              })}
            </>,
          )
        : null}
    </View>
  );
}

function UnrecognizedQuestion() {
  const colors = usePalette();
  return (
    <View style={[styles.card, { borderColor: colors.border }]}>
      <Text style={{ color: colors.ink }}>
        A question needs your attention. Open this chat in Reliant on the web to answer it.
      </Text>
    </View>
  );
}

function QuestionFormCard({
  form,
  asyncQuestion,
  draft,
  submission,
  onDraft,
  onSubmit,
}: {
  form: QuestionForm;
  asyncQuestion: boolean;
  draft?: Answer[];
  submission?: Submission;
  onDraft: (answers: Answer[]) => void;
  onSubmit: (answers: Answer[]) => void;
}) {
  const colors = usePalette();
  const answers: Answer[] = draft ?? form.items.map(({ question }) => ({ question, selected: [] }));
  const busy = submission === "sending";
  const valid = completeAnswers(form, answers);
  function update(index: number, change: Partial<Answer>) {
    onDraft(answers.map((a, i) => (i === index ? { ...a, ...change } : a)));
  }
  if (submission === "sent")
    return (
      <Text accessibilityLiveRegion="polite" style={{ color: colors.quiet, padding: 12 }}>
        Answer sent.
      </Text>
    );
  return (
    <View style={[styles.card, { borderColor: colors.border, backgroundColor: colors.surface }]}>
      <Text style={[styles.heading, { color: colors.ink }]}>
        {form.task ? "To do for you" : "Question for you"}
        {asyncQuestion ? " · not blocking" : ""}
      </Text>
      {form.items.map((item, i) => {
        const answer = answers[i];
        const options = form.task
          ? [
              { label: "Done", description: "" },
              { label: "Not done", description: "" },
            ]
          : item.options;
        return (
          <View key={i} style={styles.group}>
            <AgentMarkdown content={item.question} />
            {options.map((option, j) => {
              const selected = answer.selected.includes(option.label);
              return (
                <Pressable
                  key={j}
                  accessibilityRole={item.allowMultiple && !form.task ? "checkbox" : "radio"}
                  accessibilityState={{ checked: selected, disabled: busy }}
                  disabled={busy}
                  onPress={() => {
                    const next =
                      item.allowMultiple && !form.task
                        ? selected
                          ? answer.selected.filter((s) => s !== option.label)
                          : [...answer.selected, option.label]
                        : [option.label];
                    update(i, {
                      selected: next,
                      ...(!item.allowMultiple && !form.task ? { freetext: undefined } : {}),
                    });
                  }}
                  style={[styles.option, { borderColor: selected ? colors.action : colors.border }]}
                >
                  <Text style={{ color: colors.ink }}>
                    {selected ? "● " : "○ "}
                    {option.label}
                  </Text>
                  {option.description ? (
                    <Text style={{ color: colors.quiet }}>{option.description}</Text>
                  ) : null}
                </Pressable>
              );
            })}
            <TextInput
              accessibilityLabel={
                form.task ? `Note for ${item.question}` : `Your answer to ${item.question}`
              }
              placeholder={form.task ? "Add a note (optional)" : "Or write your own answer"}
              placeholderTextColor={colors.quiet}
              value={answer.freetext ?? ""}
              editable={!busy}
              onChangeText={(text) =>
                update(i, {
                  freetext: text,
                  ...(!item.allowMultiple && !form.task && text ? { selected: [] } : {}),
                })
              }
              multiline
              style={[styles.input, { color: colors.ink, borderColor: colors.border }]}
            />
          </View>
        );
      })}
      {submission === "failed" ? (
        <Text accessibilityRole="alert" style={{ color: colors.danger }}>
          Couldn’t send your answer. Your response is still here. Try again or check on the web.
        </Text>
      ) : null}
      <Pressable
        accessibilityRole="button"
        accessibilityState={{ disabled: !valid || busy }}
        disabled={!valid || busy}
        accessibilityLabel={form.task ? "Send update" : "Send answer"}
        onPress={() => {
          if (valid && !busy) onSubmit(answers);
        }}
        style={[
          styles.submit,
          { backgroundColor: colors.action, opacity: valid && !busy ? 1 : 0.5 },
        ]}
      >
        <Text style={[styles.submitText, { color: colors.onAction }]}>
          {busy ? "Sending…" : form.task ? "Send update" : "Send answer"}
        </Text>
      </Pressable>
    </View>
  );
}

const styles = StyleSheet.create({
  list: { flexShrink: 0, width: "100%", maxWidth: 720, alignSelf: "center" },
  inlineList: { flexShrink: 1, maxHeight: "38%" },
  panel: { flexGrow: 0 },
  navigation: {
    flexDirection: "row",
    justifyContent: "space-between",
    alignItems: "center",
    minHeight: 44,
  },
  navButton: { minWidth: 44, minHeight: 44, justifyContent: "center", alignItems: "center" },
  summary: {
    marginHorizontal: 16,
    paddingHorizontal: 14,
    minHeight: 44,
    borderRadius: 14,
    flexDirection: "row",
    alignItems: "center",
    gap: 10,
  },
  summaryText: { fontSize: 14, fontWeight: "600", flex: 1 },
  reviewLabel: { fontSize: 13, fontWeight: "600" },
  browserAction: { alignSelf: "flex-start", minHeight: 44, justifyContent: "center" },
  card: {
    marginHorizontal: 16,
    marginTop: 8,
    padding: 12,
    borderRadius: 14,
    borderWidth: StyleSheet.hairlineWidth,
    gap: 8,
  },
  heading: { fontWeight: "700", fontSize: 16 },
  group: { gap: 8 },
  option: { borderWidth: 1, borderRadius: 8, padding: 10, minHeight: 44, justifyContent: "center" },
  input: { borderWidth: 1, borderRadius: 8, padding: 10, minHeight: 44 },
  submit: {
    alignSelf: "flex-start",
    paddingHorizontal: 16,
    minHeight: 44,
    justifyContent: "center",
    borderRadius: 12,
  },
  submitText: { fontWeight: "600" },
});

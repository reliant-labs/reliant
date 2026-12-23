import { useCallback, useImperativeHandle, useRef, useState } from "react";
import { ChatTextArea } from "./ChatTextArea";
import { ComposerActionSlot } from "./ChatActionButtons";
import { ComposerFrame, ComposerGrid } from "./ComposerFrame";
import { ComposerModelButton, ComposerSettingsPopover } from "./ComposerModelButton";
import { ComposerOptions, type AttachKind, type ComposerOptionsPage } from "./ComposerOptions";
import { ModelSettingsPage } from "./settings/ModelSettingsPage";
import { useCoarsePointer } from "./useCoarsePointer";
import { AttachmentPreview, UploadChip } from "./AttachmentPreview";
import { useComposerUploads } from "./useComposerUploads";
import { useAttachmentStore } from "../../store/attachmentStore";
import { useModels } from "../../store/globalDataStore";
import { getAcceptedMimeTypes } from "../../lib/filetypes";
import { DictateButton } from "../Voice/DictateButton";
import { DictationBar } from "../Voice/DictationBar";
import { useDictation } from "../Voice/useDictation";

export interface GeneralConversationInputProps {
  draft: string;
  onDraftChange: (text: string) => void;
  onSend: (attachmentIds?: string[], params?: Record<string, unknown>) => Promise<boolean>;
  onStop?: () => void;
  busy?: boolean;
  sending?: boolean;
  sessionId: string;
  orgId: string | null;
  textareaRef?: React.Ref<HTMLTextAreaElement>;
}

/** General scope uses the shared composer without project workflow state. */
export function GeneralConversationInput({ draft, onDraftChange, onSend, onStop, busy = false, sending = false, sessionId, orgId, textareaRef }: GeneralConversationInputProps) {
  const [model, setModel] = useState<Record<string, unknown> | null>(null);
  const [optionsPage, setOptionsPage] = useState<ComposerOptionsPage | null>(null);
  const [modelOpen, setModelOpen] = useState(false);
  const coarsePointer = useCoarsePointer();
  const fileRef = useRef<HTMLInputElement>(null);
  const photoRef = useRef<HTMLInputElement>(null);
  const cameraRef = useRef<HTMLInputElement>(null);
  const { models, tiers } = useModels();
  const id = typeof model?.id === "string" ? model.id : undefined;
  const tag = Array.isArray(model?.tags) ? model.tags[0] as string | undefined : undefined;
  const resolvedId = id ?? tiers?.[tag ?? "flagship"]?.modelId;
  const resolved = models.find((item) => !item.local?.daemonId && (item.id === resolvedId || item.id.split("@")[0] === resolvedId));
  const name = resolved?.name ?? tag ?? (id ? undefined : "Auto");
  const label = name ?? id;
  const attach = useAttachmentStore((s) => s.attachFile);
  const remove = useAttachmentStore((s) => s.removeAttachment);
  const attachments = useAttachmentStore((s) => s.attachments.get(sessionId));
  const attachInOrg = useCallback((session: string, file: File) => attach(session, file, orgId), [attach, orgId]);
  const uploads = useComposerUploads(attachInOrg, remove, sessionId);
  const rows = attachments ?? [];
  const editorRef = useRef<HTMLTextAreaElement>(null);
  useImperativeHandle(textareaRef, () => editorRef.current!, []);
  // Its host remounts this composer for another chat, so this one's draft is always the same.
  const keep = useRef(onDraftChange);
  keep.current = onDraftChange;
  const { dictation, hasWords, submitAfter, waiting } = useDictation({
    textarea: editorRef,
    value: draft,
    setValue: onDraftChange,
    keepDraft: useCallback((text: string) => keep.current(text), []),
    submit: () => void send(),
  });
  const hasText = Boolean(draft.trim()) || hasWords;
  const hasContent = hasText || rows.length > 0;
  const send = async () => {
    if (sending || busy || uploads.hasPending() || submitAfter() || !hasContent) return;
    const submitted = rows.map((a) => a.id);
    if (await onSend(submitted.length ? submitted : undefined, model ? { model } : undefined)) {
      for (const attachmentId of submitted) remove(sessionId, attachmentId);
    }
  };
  const pick = (kind: AttachKind) => {
    setOptionsPage(null);
    (kind === "photos" ? photoRef : kind === "camera" ? cameraRef : fileRef).current?.click();
  };
  const onFiles = (event: React.ChangeEvent<HTMLInputElement>) => {
    const files = Array.from(event.target.files ?? []);
    event.target.value = "";
    void uploads.add(sessionId, files);
  };
  const modelPage = (onBack: () => void, onClose: () => void, hideClose = false) => (
    <ModelSettingsPage value={model} onChange={(value) => setModel(value as Record<string, unknown>)} onBack={onBack} onClose={onClose} hideClose={hideClose} withoutSandbox />
  );
  const modelButton = coarsePointer ? null : (
    <ComposerSettingsPopover
      open={modelOpen}
      onOpenChange={setModelOpen}
      trigger={(triggerProps) => <ComposerModelButton triggerProps={triggerProps} name={name} pinnedId={id} open={modelOpen} />}
    >
      {({ close }) => modelPage(close, close)}
    </ComposerSettingsPopover>
  );
  return (
    <ComposerFrame streaming={busy} options={optionsPage && <ComposerOptions page={optionsPage} onNavigate={setOptionsPage} onClose={() => setOptionsPage(null)} attach={{ camera: coarsePointer, disabled: sending, onPick: pick }} configure={null} modelOnly={{ value: label, render: (onBack) => modelPage(onBack, () => setOptionsPage(null), true) }} />}>
      <input ref={fileRef} type="file" multiple accept={getAcceptedMimeTypes()} className="hidden" onChange={onFiles} />
      <input ref={photoRef} type="file" multiple accept="image/*" className="hidden" onChange={onFiles} />
      <input ref={cameraRef} type="file" accept="image/*" capture="environment" className="hidden" onChange={onFiles} />
      <DictationBar dictation={dictation} />
      <ComposerGrid
        onOpenOptions={() => setOptionsPage({ id: "root" })}
        chips={(rows.length > 0 || uploads.uploads.length > 0) && <><AttachmentPreview attachments={rows} onRemove={(attachmentId) => remove(sessionId, attachmentId)} />{uploads.uploads.map((upload) => <UploadChip key={upload.id} name={upload.file.name} failed={upload.status === "failed"} onRetry={() => void uploads.retry(upload.id)} onCancel={() => uploads.cancel(upload.id)} />)}</>}
        editor={<ChatTextArea ref={editorRef} dictation={dictation} isolated value={draft} onChange={onDraftChange} onSend={() => void send()} onStop={onStop} isStreaming={busy} placeholder="Message Reliant" />}
        tools={modelButton}
        action={<div className="flex items-center gap-1"><DictateButton dictation={dictation} disabled={sending} /><ComposerActionSlot onSend={() => void send()} onStop={onStop} isStreaming={busy && !!onStop} hasContent={hasContent} hasText={hasText} disabled={sending || busy || uploads.uploads.length > 0} waiting={waiting} sendKeyHint="Enter" /></div>}
      />
    </ComposerFrame>
  );
}

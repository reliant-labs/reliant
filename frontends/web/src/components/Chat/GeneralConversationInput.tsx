import { useCallback, useEffect, useImperativeHandle, useRef, useState } from "react";
import { ChatTextArea } from "./ChatTextArea";
import { ComposerActionSlot } from "./ChatActionButtons";
import { ComposerFrame, ComposerGrid } from "./ComposerFrame";
import { ComposerModelButton, ComposerSettingsPopover } from "./ComposerModelButton";
import { ComposerOptions, type AttachKind, type ComposerOptionsPage } from "./ComposerOptions";
import { ModelSettingsPage } from "./settings/ModelSettingsPage";
import { useCoarsePointer } from "./useCoarsePointer";
import { useQuoteTarget } from "./quoteTarget";
import { AttachmentPreview, UploadChip } from "./AttachmentPreview";
import { useComposerUploads } from "./useComposerUploads";
import { useAttachmentStore } from "../../store/attachmentStore";
import { useModels } from "../../store/globalDataStore";
import { getAcceptedMimeTypes, getUnsupportedFileMessage, isFileTypeSupported } from "../../lib/filetypes";
import { toast } from "../../lib/toast-manager";
import { useDragAndDrop } from "../../hooks/useDragAndDrop";
import { DragDropOverlay } from "./DragDropOverlay";
import { CHAT_ATTACHMENT_MAX_BYTES } from "../../store/machineUploadStore";
import { VoiceMicButton } from "../Voice/VoiceMicButton";
import { DictateButton } from "../Voice/DictateButton";
import { DictationBar } from "../Voice/DictationBar";
import { useDictation } from "../Voice/useDictation";
import { ComposerCallBar, useComposerOnCall } from "../Voice/ComposerCallBar";
import { takesTyping, typeOnCall, useVoiceCallStore } from "../Voice/voiceCallStore";

export interface GeneralConversationInputProps {
  draft: string;
  onDraftChange: (text: string) => void;
  onSend: (attachmentIds?: string[], params?: Record<string, unknown>) => Promise<boolean>;
  onStop?: () => void;
  busy?: boolean;
  sending?: boolean;
  sessionId: string;
  orgId: string | null;
  chatId?: string;
  textareaRef?: React.Ref<HTMLTextAreaElement>;
}

/**
 * General scope uses the shared composer without project workflow state. Its
 * mic only dictates; a conversation a call began can be called again.
 */
export function GeneralConversationInput({ draft, onDraftChange, onSend, onStop, busy = false, sending = false, sessionId, orgId, chatId, textareaRef }: GeneralConversationInputProps) {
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
  const clear = useAttachmentStore((s) => s.clearAttachments);
  const attachments = useAttachmentStore((s) => s.attachments.get(sessionId));
  const attachInOrg = useCallback((session: string, file: File) => attach(session, file, orgId), [attach, orgId]);
  const uploads = useComposerUploads(attachInOrg, remove, sessionId);
  const onCall = useComposerOnCall(chatId);
  const typesToCall = useVoiceCallStore((s) => takesTyping(s, chatId));
  const rows = attachments ?? [];
  const editorRef = useRef<HTMLTextAreaElement>(null);
  useImperativeHandle(textareaRef, () => editorRef.current!, []);
  // Its host remounts this composer for another chat, so this one's draft is always the same.
  const keep = useRef(onDraftChange);
  keep.current = onDraftChange;
  const { dictation, dictating, hasWords, submitAfter, waiting } = useDictation({
    textarea: editorRef,
    value: draft,
    setValue: onDraftChange,
    keepDraft: useCallback((text: string) => keep.current(text), []),
    submit: () => void send(),
  });
  useQuoteTarget({
    chatId,
    textarea: editorRef,
    text: draft,
    write: (text) => {
      if (!dictation.edit(text)) onDraftChange(text);
    },
  });
  const hasText = Boolean(draft.trim()) || hasWords;
  const hasContent = hasText || rows.length > 0;
  const submitting = useRef(false);
  const send = async () => {
    if (sending || submitting.current || uploads.hasPending() || submitAfter() || !hasContent) return;
    if (typesToCall && rows.length === 0 && typeOnCall(chatId, draft)) {
      onDraftChange("");
      return;
    }
    if (busy) return;
    const submitted = rows.map((a) => a.id);
    submitting.current = true;
    try {
      if (await onSend(submitted.length ? submitted : undefined, model ? { model } : undefined)) {
        // Unlike removing an unsent chip, this must not delete the attachment
        // on the server: the message and the model still need its bytes.
        clear(sessionId, submitted);
      }
    } finally {
      submitting.current = false;
    }
  };
  const { isDragging, isValidDrag, handlers, handlePaste, processFiles } = useDragAndDrop({
    onDrop: async (files) => {
      if (submitting.current) return;
      const supported = files.filter((file) => {
        if (isFileTypeSupported(file.name)) return true;
        toast.error(getUnsupportedFileMessage(file.name), { duration: 6000 });
        return false;
      });
      if (supported.length) await uploads.add(sessionId, supported);
    },
    // Validate by filename after the drop, including source files and
    // documents with an empty or generic MIME type. There is no machine fallback.
    allowedMimeTypes: [],
    acceptAnyType: true,
    maxFileSize: CHAT_ATTACHMENT_MAX_BYTES,
    disabled: sending,
  });
  const containerRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const paste = (event: ClipboardEvent) => {
      if (event.target instanceof HTMLTextAreaElement && containerRef.current?.contains(event.target) && !event.defaultPrevented) {
        handlePaste(event);
      }
    };
    document.addEventListener("paste", paste);
    return () => document.removeEventListener("paste", paste);
  }, [handlePaste]);
  const pick = (kind: AttachKind) => {
    setOptionsPage(null);
    (kind === "photos" ? photoRef : kind === "camera" ? cameraRef : fileRef).current?.click();
  };
  const onFiles = (event: React.ChangeEvent<HTMLInputElement>) => {
    const files = Array.from(event.target.files ?? []);
    event.target.value = "";
    void processFiles(files);
  };
  const typingToCall = typesToCall && rows.length === 0 && uploads.uploads.length === 0;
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
    <ComposerFrame
      containerRef={containerRef}
      streaming={busy}
      dragging={isDragging}
      dragHandlers={handlers}
      overlay={<DragDropOverlay isDragging={isDragging} isValid={isValidDrag} />}
      options={optionsPage && <ComposerOptions page={optionsPage} onNavigate={setOptionsPage} onClose={() => setOptionsPage(null)} attach={{ camera: coarsePointer, disabled: sending, onPick: pick }} configure={null} modelOnly={{ value: label, render: (onBack) => modelPage(onBack, () => setOptionsPage(null), true) }} />}
    >
      <ComposerCallBar chatId={chatId} />
      <DictationBar dictation={dictation} />
      <input ref={fileRef} type="file" multiple accept={getAcceptedMimeTypes()} className="hidden" onChange={onFiles} />
      <input ref={photoRef} type="file" multiple accept="image/*" className="hidden" onChange={onFiles} />
      <input ref={cameraRef} type="file" accept="image/*" capture="environment" className="hidden" onChange={onFiles} />
      <ComposerGrid
        onOpenOptions={() => setOptionsPage({ id: "root" })}
        chips={(rows.length > 0 || uploads.uploads.length > 0) && <><AttachmentPreview attachments={rows} onRemove={(attachmentId) => { if (!submitting.current && !sending) remove(sessionId, attachmentId); }} />{uploads.uploads.map((upload) => <UploadChip key={upload.id} name={upload.file.name} failed={upload.status === "failed"} onRetry={() => void uploads.retry(upload.id)} onCancel={() => uploads.cancel(upload.id)} />)}</>}
        editor={<ChatTextArea ref={editorRef} dictation={dictation} isolated value={draft} onChange={onDraftChange} onSend={() => void send()} onStop={onStop} isStreaming={busy && !typingToCall} placeholder={onCall ? "Or type a message" : "Message Reliant"} />}
        tools={!onCall && modelButton}
        action={<div className="flex items-center gap-1">
          {!dictating && <VoiceMicButton chatId={chatId} />}
          <DictateButton dictation={dictation} disabled={sending} />
          <ComposerActionSlot onSend={() => void send()} onStop={onStop} isStreaming={busy && !!onStop && !(typingToCall && hasText)} hasContent={hasContent} hasText={hasText} disabled={sending || (busy && !typingToCall) || uploads.uploads.length > 0} waiting={waiting} dictating={dictating} sendKeyHint="Enter" />
        </div>}
      />
    </ComposerFrame>
  );
}

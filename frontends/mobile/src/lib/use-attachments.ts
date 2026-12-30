import { useCallback, useEffect, useRef, useState } from "react";
import * as DocumentPicker from "expo-document-picker";
import * as ImagePicker from "expo-image-picker";
import {
  deleteUploadedAttachment,
  uploadPickedAttachment,
  type PickedAttachment,
} from "./attachments";
import { getIdentityEpoch } from "./auth/session-token";

export type AttachmentDraft = {
  key: number;
  name: string;
  status: "uploading" | "ready" | "error";
  id?: string;
  error?: string;
};

function message(error: unknown): string {
  return error instanceof Error ? error.message : "Unable to attach file.";
}

/** One instance per composer. Clear only after the message has been accepted. */
export function useAttachments(orgId?: string | null) {
  const [attachments, setAttachments] = useState<AttachmentDraft[]>([]);
  const [pickerError, setPickerError] = useState<string | null>(null);
  const nextKey = useRef(0);
  const active = useRef(new Set<number>());
  const uploaded = useRef(new Map<number, string>());
  const retained = useRef(new Set<string>());
  const picker = useRef(0);
  const alive = useRef(true);
  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);

  const add = useCallback(
    (file: PickedAttachment, epoch: number) => {
      const key = ++nextKey.current;
      active.current.add(key);
      setAttachments((items) => [...items, { key, name: file.name, status: "uploading" }]);
      void uploadPickedAttachment(file, orgId)
        .then((id) => {
          if (epoch !== getIdentityEpoch()) return;
          if (!active.current.has(key) || !alive.current) {
            // A removed in-flight draft must not reappear or leak an uploaded file.
            void deleteUploadedAttachment(id).catch(() => {});
            return;
          }
          uploaded.current.set(key, id);
          setAttachments((items) =>
            items.map((item) => (item.key === key ? { ...item, status: "ready", id } : item)),
          );
        })
        .catch((error: unknown) => {
          if (epoch === getIdentityEpoch() && active.current.has(key) && alive.current) {
            setAttachments((items) =>
              items.map((item) =>
                item.key === key ? { ...item, status: "error", error: message(error) } : item,
              ),
            );
          }
        });
    },
    [orgId],
  );

  const pick = useCallback(
    async (choose: () => Promise<PickedAttachment[]>) => {
      const selection = ++picker.current;
      const epoch = getIdentityEpoch();
      const current = () =>
        alive.current && epoch === getIdentityEpoch() && selection === picker.current;
      setPickerError(null);
      try {
        const files = await choose();
        if (current()) files.forEach((file) => add(file, epoch));
      } catch (error) {
        if (current()) setPickerError(message(error));
      }
    },
    [add],
  );

  const pickFiles = () =>
    pick(async () => {
      const result = await DocumentPicker.getDocumentAsync({
        multiple: true,
        copyToCacheDirectory: true,
      });
      return result.canceled ? [] : result.assets;
    });

  const pickPhotos = () =>
    pick(async () => {
      const result = await ImagePicker.launchImageLibraryAsync({
        mediaTypes: ["images"],
        allowsMultipleSelection: true,
        quality: 1,
      });
      return result.canceled
        ? []
        : result.assets.map((asset) => {
            const extension =
              asset.mimeType === "image/png"
                ? "png"
                : asset.mimeType === "image/webp"
                  ? "webp"
                  : asset.mimeType === "image/gif"
                    ? "gif"
                    : asset.mimeType === "image/jpeg"
                      ? "jpg"
                      : "";
            return {
              uri: asset.uri,
              name: asset.fileName || (extension ? `photo.${extension}` : "photo"),
              mimeType: asset.mimeType,
              size: asset.fileSize,
            };
          });
    });

  const remove = useCallback((key: number) => {
    active.current.delete(key);
    const id = uploaded.current.get(key);
    uploaded.current.delete(key);
    if (id && !retained.current.delete(id)) void deleteUploadedAttachment(id).catch(() => {});
    setAttachments((items) => items.filter((candidate) => candidate.key !== key));
  }, []);
  // Once submitted, even a lost RPC response may belong to a committed message.
  const retain = useCallback((ids: string[]) => {
    for (const id of ids) retained.current.add(id);
  }, []);

  // Successful sends own their attachments; clearing must not delete them.
  const clear = useCallback(() => {
    picker.current++;
    active.current.clear();
    uploaded.current.clear();
    retained.current.clear();
    setAttachments([]);
    setPickerError(null);
  }, []);

  const discard = useCallback(() => {
    for (const id of uploaded.current.values()) {
      if (!retained.current.has(id)) void deleteUploadedAttachment(id).catch(() => {});
    }
    clear();
  }, [clear]);

  return {
    attachments,
    pickerError,
    pickFiles,
    pickPhotos,
    remove,
    clear,
    discard,
    retain,
    attachmentIds: attachments.flatMap((item) =>
      item.status === "ready" && item.id ? [item.id] : [],
    ),
    isPending: attachments.some((item) => item.status === "uploading"),
    hasErrors: attachments.some((item) => item.status === "error"),
  };
}
export type AttachmentControlsState = ReturnType<typeof useAttachments>;

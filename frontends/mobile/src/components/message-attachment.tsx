import { base64Encode } from "@bufbuild/protobuf/wire";
import { useEffect, useState } from "react";
import { ActivityIndicator, Image, Pressable, StyleSheet, Text, View } from "react-native";
import { AttachmentService } from "../gen/reliant/v1/attachment_pb";
import type { Attachment } from "../gen/reliant/v1/chat_pb";
import { getIdentityEpoch, onSessionTokenChange } from "../lib/auth/session-token";
import { connectClient, transportForIdentity } from "../lib/connect";
import { usePalette } from "../lib/theme";
import { ChatSheet } from "./chat-sheet";
import { NativeIcon } from "./native-icon";

type AttachmentInfo = Pick<Attachment, "id" | "filename" | "mimeType">;

type ImageState = { status: "loading" } | { status: "error" } | { status: "ready"; uri: string };

/** A sent image is loaded only on demand, through the identity-bound RPC. */
export function MessageAttachment({ attachment }: { attachment: AttachmentInfo }) {
  return <AttachmentChip key={attachment.id} attachment={attachment} />;
}

function AttachmentChip({ attachment }: { attachment: AttachmentInfo }) {
  const colors = usePalette();
  const [open, setOpen] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const [image, setImage] = useState<ImageState>({ status: "loading" });
  const imageAttachment =
    attachment.mimeType?.toLowerCase().startsWith("image/") && !!attachment.id;
  const name = attachment.filename || "Attachment";

  useEffect(
    () =>
      onSessionTokenChange(() => {
        setOpen(false);
        setImage({ status: "loading" });
      }),
    [],
  );
  useEffect(() => {
    if (!open || !imageAttachment) return;
    const epoch = getIdentityEpoch();
    const controller = new AbortController();
    void connectClient(AttachmentService, transportForIdentity(epoch))
      .getAttachment({ id: attachment.id }, { signal: controller.signal, timeoutMs: 60000 })
      .then((response) => {
        if (controller.signal.aborted || getIdentityEpoch() !== epoch) return;
        const mime = response.attachment?.mimeType?.toLowerCase();
        // Never use a URL supplied in metadata; only display returned image bytes.
        if (
          response.attachment?.id !== attachment.id ||
          !mime ||
          !/^image\/(png|jpe?g|gif|webp|heic|heif|avif|bmp|tiff)$/.test(mime) ||
          !response.content.length
        )
          throw new Error("No image content");
        setImage({ status: "ready", uri: `data:${mime};base64,${base64Encode(response.content)}` });
      })
      .catch(() => {
        if (!controller.signal.aborted && getIdentityEpoch() === epoch)
          setImage({ status: "error" });
      });
    return () => controller.abort();
  }, [open, attachment.id, imageAttachment, attempt]);

  const close = () => {
    setOpen(false);
    setImage({ status: "loading" });
  };
  const chip = (
    <>
      <NativeIcon name="paperclip" color={colors.quiet} size={13} />
      <Text style={[styles.label, { color: colors.ink }]}>{name}</Text>
    </>
  );
  const chipStyle = [
    styles.chip,
    { borderColor: colors.border, backgroundColor: colors.background },
  ];
  if (!imageAttachment) return <View style={chipStyle}>{chip}</View>;
  return (
    <>
      <Pressable
        accessibilityRole="button"
        accessibilityLabel={`View image ${name}`}
        onPress={() => setOpen(true)}
        style={chipStyle}
      >
        {chip}
      </Pressable>
      {open ? (
        <ChatSheet visible onClose={close} title={name} scroll={false}>
          <View style={styles.viewer}>
            {image.status === "loading" ? (
              <ActivityIndicator accessibilityLabel="Loading image" />
            ) : null}
            {image.status === "error" ? (
              <View style={styles.error}>
                <Text style={{ color: colors.ink }}>Could not load image.</Text>
                <Pressable
                  accessibilityRole="button"
                  accessibilityLabel="Retry loading image"
                  onPress={() => {
                    setImage({ status: "loading" });
                    setAttempt((n) => n + 1);
                  }}
                >
                  <Text style={{ color: colors.action }}>Retry</Text>
                </Pressable>
              </View>
            ) : null}
            {image.status === "ready" ? (
              <Image
                accessibilityLabel={name}
                source={{ uri: image.uri, cache: "reload" }}
                resizeMode="contain"
                style={styles.image}
                onError={() => setImage({ status: "error" })}
              />
            ) : null}
          </View>
        </ChatSheet>
      ) : null}
    </>
  );
}

const styles = StyleSheet.create({
  chip: {
    flexDirection: "row",
    alignItems: "center",
    gap: 6,
    borderWidth: 1,
    borderRadius: 8,
    paddingHorizontal: 10,
    paddingVertical: 7,
    minHeight: 44,
    maxWidth: "100%",
  },
  label: { flexShrink: 1, fontSize: 13 },
  viewer: { flex: 1, alignItems: "center", justifyContent: "center", padding: 12 },
  image: { width: "100%", height: "100%" },
  error: { alignItems: "center", gap: 12 },
});

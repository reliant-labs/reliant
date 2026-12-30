import { File } from "expo-file-system";
import { AttachmentService } from "../gen/reliant/v1/attachment_pb";
import { connectClient, transportForIdentity } from "./connect";

// The web composer uses the same ceiling. The server may enforce a lower limit.
export const MAX_ATTACHMENT_BYTES = 50 * 1024 * 1024;

export type PickedAttachment = {
  uri: string;
  name: string;
  mimeType?: string | null;
  size?: number | null;
};

export function validateAttachmentSize(size: number): void {
  if (!Number.isFinite(size) || size <= 0)
    throw new Error("The file is empty or its size is unavailable.");
  if (size > MAX_ATTACHMENT_BYTES) throw new Error("File is larger than 50 MB.");
}

export async function uploadPickedAttachment(
  file: PickedAttachment,
  orgId?: string | null,
): Promise<string> {
  const client = connectClient(AttachmentService, transportForIdentity());
  // Check metadata before allocating the bytes, and check again afterwards in
  // case the picker provided stale metadata. Never trust a missing size as zero.
  const local = new File(file.uri);
  if (file.size != null) validateAttachmentSize(file.size);
  validateAttachmentSize(local.size);
  const content = await local.bytes();
  validateAttachmentSize(content.byteLength);
  const wireBytes = Math.ceil((content.byteLength * 4) / 3);
  const timeoutMs = Math.max(60_000, Math.ceil((wireBytes / (128 * 1024)) * 1000) + 30_000);
  const response = await client.uploadAttachment(
    {
      filename: file.name,
      content,
      mimeType: file.mimeType || "",
      ...(orgId ? { orgId } : {}),
    },
    { timeoutMs },
  );
  if (!response.attachment?.id) throw new Error("Upload failed: no attachment returned.");
  return response.attachment.id;
}

export async function deleteUploadedAttachment(id: string): Promise<void> {
  await connectClient(AttachmentService, transportForIdentity()).deleteAttachment({ id });
}

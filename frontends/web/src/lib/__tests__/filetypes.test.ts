// Copyright (c) 2027 Reliant Labs
import { describe, expect, it } from "vitest";
import {
  DOCUMENT_EXTENSIONS,
  getAcceptedMimeTypes,
  getUnsupportedFileMessage,
  IMAGE_EXTENSIONS,
  isFileTypeSupported,
  TEXT_EXTENSIONS,
  VIDEO_EXTENSIONS,
} from "../filetypes";

describe("the file picker", () => {
  const accepted = getAcceptedMimeTypes().split(",");

  it("offers every extension that can be attached", () => {
    for (const ext of [...IMAGE_EXTENSIONS, ...VIDEO_EXTENSIONS, ...DOCUMENT_EXTENSIONS, ...TEXT_EXTENSIONS]) {
      expect(isFileTypeSupported(`file${ext}`)).toBe(true);
      expect(accepted).toContain(ext);
    }
  });

  it("offers videos by type, for a picker that ignores extensions", () => {
    expect(accepted).toEqual(expect.arrayContaining(["video/mp4", "video/webm", "video/quicktime"]));
  });
});

it("names videos and PDFs among what is supported", () => {
  expect(getUnsupportedFileMessage("a.zip")).toMatch(/videos \(mp4, webm, mov\), PDFs/);
});

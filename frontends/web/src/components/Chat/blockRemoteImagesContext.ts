// Copyright (c) 2026 Reliant Labs

import { createContext } from "react";

/**
 * MarkdownRenderer's `blockRemoteImages` for a whole subtree. ChatContainer
 * sets it from what started the chat's run, so no renderer of a chat's text
 * has to pass it on.
 */
export const BlockRemoteImagesContext = createContext(false);

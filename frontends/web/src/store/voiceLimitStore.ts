// Copyright (c) 2026 Reliant Labs

/**
 * Why this person is not offered voice (calls and dictation), when the server
 * says so: today, the free sandbox trial's AI credit does not include it.
 * The model list carries the answer (store/globalDataStore writes it here);
 * it is its own store so the voice controls need nothing else of that one.
 */

import { create } from "zustand";

export const useVoiceLimitStore = create<{ reason: string }>(() => ({ reason: "" }));

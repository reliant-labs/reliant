// Copyright (c) 2026 Reliant Labs

import { createContext } from "react";

import type { GtmItem } from "@/gen/reliant/v1/gtm_pb";

/** A write in the item dialog hands back the item it wrote, so the dialog shows that revision at once. */
export const ItemSavedContext = createContext<(item: GtmItem | undefined) => void>(() => {});

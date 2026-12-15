// Copyright (c) 2026 Reliant Labs

/**
 * Which {@link ServiceAccountsApi} Settings › Engine apps and its nav entry
 * talk to. The default is the unwired one (no generated client for
 * ServiceAccountService yet: services/controlPlane/serviceAccounts.ts), which
 * keeps the page hidden; tests and fixtures provide the in-memory one.
 */

import { createContext, useContext, type ReactNode } from "react";

import { type ServiceAccountsApi, unwiredServiceAccountsApi } from "@/services/controlPlane/serviceAccounts";

const ServiceAccountsApiContext = createContext<ServiceAccountsApi>(unwiredServiceAccountsApi);

export function ServiceAccountsApiProvider({ api, children }: { api: ServiceAccountsApi; children: ReactNode }) {
  return <ServiceAccountsApiContext.Provider value={api}>{children}</ServiceAccountsApiContext.Provider>;
}

export function useServiceAccountsApi(): ServiceAccountsApi {
  return useContext(ServiceAccountsApiContext);
}

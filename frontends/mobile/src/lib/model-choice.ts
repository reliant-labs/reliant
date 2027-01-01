import type { JsonValue } from "@bufbuild/protobuf";
import { type ModelInfo } from "../gen/reliant/v1/catalog_pb";

// Only an exact catalog ID identifies a model; tags, profiles and CEL expressions
// are resolved by the server at execution time, not by catalog order.
export function modelLabelForId(id: unknown, models: ModelInfo[]): string | undefined {
  if (typeof id !== "string" || !id || /[{}\s]/.test(id)) return undefined;
  const names = new Set(
    models.filter((model) => model.id === id).map((model) => model.name || model.id),
  );
  return names.size === 1 ? [...names][0] : undefined;
}

export function modelChoice(model: ModelInfo, noMachine: boolean) {
  if (model.local && (!model.local.online || (noMachine && model.local.daemonId))) return null;
  const source = model.local?.daemonId
    ? `local:${model.local.daemonId}`
    : model.local?.endpointId
      ? `endpoint:${model.local.endpointId}`
      : "";
  const selector: JsonValue = source ? { id: model.id, providers: [source] } : { id: model.id };
  const key = JSON.stringify(selector);
  const provider = model.local?.machineName || model.provider;
  return {
    key,
    label: provider ? `${model.name || model.id} · ${provider}` : model.name || model.id,
    selector,
  };
}

import type { ModelInfo, ProviderInfo } from "@/types/api";
import { get, post } from "./client";

export function listProviders(signal?: AbortSignal) {
  return get<ProviderInfo[]>("/api/fkteams/providers", {signal});
}

export function listProviderModels(request: {
  provider: string;
  base_url?: string;
  api_key?: string;
  clear_api_key?: boolean;
  model_id?: string;
  original_id?: string;
  extra_headers?: string;
}) {
  return post<ModelInfo[]>("/api/fkteams/providers/models", request);
}

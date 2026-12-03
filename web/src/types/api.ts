export interface APIResponse<T> {
  error_code?: string;
  code: number;
  message?: string;
  data: T;
}

export interface VersionInfo {
  version: string;
  commit?: string;
  build_time?: string;
}

export interface AgentInfo {
  name: string;
  display_name?: string;
  description?: string;
  role?: string;
  aliases?: string[];
  builtin?: boolean;
  team_member?: boolean;
  prompt?: string;
  model_id?: string;
  tools?: string[];
}

export interface ProviderInfo {
  id: string;
  name: string;
}

export interface ModelInfo {
  id: string;
}

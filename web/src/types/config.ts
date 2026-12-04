export interface ModelConfig {
  id: string;
  name: string;
  use_for?: string[];
  provider: string;
  model: string;
  supports_vision?: boolean;
  api_key?: string;
  base_url?: string;
  extra_headers?: string;
  has_api_key?: boolean;
  clear_api_key?: boolean;
  original_id?: string;
}

export interface MemoryConfig {
  enabled?: boolean;
}

export interface ServerAuthConfig {
  enabled?: boolean;
  username?: string;
  password?: string;
  secret?: string;
}

export interface ServerConfig {
  host?: string;
  port?: number;
  log_level?: string;
  allow_origins?: string[];
  trusted_proxies?: string[];
  auth?: ServerAuthConfig;
}

export interface AgentSSHConfig {
  known_hosts_file?: string;
  host?: string;
  username?: string;
  password?: string;
}

export interface AgentConfig {
  id?: string;
  name?: string;
  description?: string;
  prompt?: string;
  model_id?: string;
  tools?: string[];
  ssh?: AgentSSHConfig;
  enabled?: boolean;
  builtin?: boolean;
  team_member?: boolean;
}

export interface AgentsConfig {
  items?: AgentConfig[];
}

export interface ChannelQQConfig {
  enabled?: boolean;
  app_id?: string;
  app_secret?: string;
  sandbox?: boolean;
  mode?: string;
  agent_id?: string;
}

export interface ChannelDiscordConfig {
  enabled?: boolean;
  token?: string;
  allow_from?: string;
  mode?: string;
  agent_id?: string;
}

export interface ChannelWeixinConfig {
  enabled?: boolean;
  base_url?: string;
  cred_path?: string;
  log_level?: string;
  allow_from?: string;
  mode?: string;
  agent_id?: string;
}

export interface ChannelsConfig {
  qq?: ChannelQQConfig;
  discord?: ChannelDiscordConfig;
  weixin?: ChannelWeixinConfig;
}

export interface TeamMemberConfig {
  id?: string;
  name?: string;
  description?: string;
  model_id?: string;
  prompt?: string;
}

export interface RoundtableConfig {
  members?: TeamMemberConfig[];
  max_iterations?: number;
}

export interface DeepPlanningConfig {
  enabled?: boolean;
}

export interface DeepWorkspaceConfig {
  enabled?: boolean;
}

export interface DeepShellConfig {
  enabled?: boolean;
  streaming?: boolean;
  timeout?: string;
}

export interface DeepDelegationConfig {
  general_agent?: boolean;
  task_tool_description?: string;
}

export interface DeepContextConfig {
  summary?: boolean;
  agents_md?: boolean;
}

export interface DeepOutputConfig {
  key?: string;
}

export interface DeepConfig {
  instruction?: string;
  max_iterations?: number;
  planning?: DeepPlanningConfig;
  workspace?: DeepWorkspaceConfig;
  shell?: DeepShellConfig;
  delegation?: DeepDelegationConfig;
  context?: DeepContextConfig;
  output?: DeepOutputConfig;
  extra_tools?: string[];
}

export interface MCPServerConfig {
  id?: string;
  name?: string;
  description?: string;
  enabled?: boolean;
  timeout?: string;
  url?: string;
  command?: string;
  env?: Record<string, string>;
  args?: string[];
  transport?: string;
}

export interface RemoteServiceRule {
  host: string;
  unit: string;
  action: string;
  decision: "confirm" | "manual";
}

export interface ToolApprovalConfig {
  remote_service_rules?: RemoteServiceRule[];
  auto_approve?: string[];
  auto_approve_terminal?: boolean;
}

export interface ToolSettingsConfig {
  mcp_servers?: MCPServerConfig[];
  approval?: ToolApprovalConfig;
}

export interface OpenAIAPIConfig {
  api_keys?: string[];
}

export interface JavaScriptToolConfig {
  id?: string;
  name?: string;
  description?: string;
  enabled?: boolean;
  timeout_ms?: number;
  read_only?: boolean;
  parameters?: Record<string, unknown>;
  source?: string;
}

export interface JavaScriptHookConfig {
  id?: string;
  name?: string;
  enabled?: boolean;
  hook_points?: string[];
  timeout_ms?: number;
  error_policy?: "ignore" | "warn" | "fail";
  priority?: number;
  source?: string;
}

export interface JavaScriptSettingsConfig {
  tools?: JavaScriptToolConfig[];
  hooks?: JavaScriptHookConfig[];
}

export interface ToolInfo {
  name: string;
  display_name?: string;
  description?: string;
  category?: string;
  builtin?: boolean;
  read_only?: boolean;
  destructive?: boolean;
  included_tools?: string[];
}

export interface RuntimeSettings {
  proxy_url?: string;
  max_iterations?: number;
  summary_tokens?: number;
  debug_context?: boolean;
}

export interface AppConfig {
  runtime?: RuntimeSettings;
  models?: ModelConfig[];
  server?: ServerConfig;
  agents?: AgentsConfig;
  channels?: ChannelsConfig;
  memory?: MemoryConfig;
  openai_api?: OpenAIAPIConfig;
  roundtable?: RoundtableConfig;
  deep?: DeepConfig;
  tools?: ToolSettingsConfig;
  javascript?: JavaScriptSettingsConfig;
  [key: string]: unknown;
}

import { Check, ChevronRight, Circle, CircleAlert, CircleSlash, Clock3, LoaderCircle } from "lucide-react";
import { type MouseEvent, type ReactNode, useEffect, useId, useMemo, useRef, useState } from "react";
import type { ToolCallDTO } from "@/types/events";
import { getToolResult } from "@/api/sessions";
import { cn } from "@/lib/cn";
import { useDisclosureState } from "./disclosureState";

export function ToolCallCard({
  tool,
  title,
  children,
  disclosureID,
  sessionID,
}: {
  tool: ToolCallDTO;
  title?: ReactNode;
  children?: ReactNode;
  disclosureID?: string;
  sessionID?: string;
}) {
  const [open, toggleOpen] = useDisclosureState(disclosureID || tool.ref || tool.id || tool.name || "tool");
  const detailsID = useId();
  const state = toolState(tool);
  const StatusIcon = state.icon;
  const summary = toolSummary(tool);
  const label = title || tool.display_name || (tool.name === "remote_terminal" ? "终端命令" : tool.name) || "tool";
  const isAgentDispatch = isAgentDispatchTool(tool);
  const showArguments = Boolean(tool.arguments);
  const showResult = Boolean((tool.result || tool.result_id) && !(isAgentDispatch && children));

  function handleToggle(event: MouseEvent<HTMLButtonElement>) {
    event.preventDefault();
    event.stopPropagation();
    toggleOpen();
  }

  return (
    <div className="min-w-0 text-sm" data-tool-call>
      <button
        className={cn(
          "flex min-h-11 w-full min-w-0 items-center gap-2 rounded-md px-2 py-1 text-left transition-colors hover:bg-muted/70 active:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring sm:min-h-10",
          state.failed ? "text-destructive" : "text-muted-foreground",
        )}
        onClick={handleToggle}
        type="button"
        aria-expanded={open}
        aria-controls={open ? detailsID : undefined}
      >
        <StatusIcon
          aria-hidden="true"
          className={cn("h-3.5 w-3.5 shrink-0", state.tone, state.spinning && "animate-spin motion-reduce:animate-none")}
        />
        <span className="max-w-[55%] truncate font-medium" title={typeof label === "string" ? label : undefined}>{label}</span>
        {summary ? <span className="min-w-0 flex-1 truncate font-mono text-xs text-muted-foreground" title={summary}>{summary}</span> : <span className="flex-1" />}
        <span className={cn("shrink-0 text-xs", state.tone, !state.showLabel && "sr-only")}>{state.label}</span>
        <ChevronRight aria-hidden="true" className={cn("h-3.5 w-3.5 shrink-0 transition-transform motion-reduce:transition-none", open && "rotate-90")} />
      </button>
      <div hidden={!open} id={detailsID} className="ml-4 space-y-2 border-l border-border/60 pb-2 pl-4 pt-1">
        {open && (tool.member_name || tool.target) ? <div className="text-xs text-muted-foreground">{tool.member_name || tool.target}</div> : null}
        {open && showArguments ? (
          <pre className="max-h-40 overflow-y-auto overflow-x-hidden whitespace-pre-wrap break-words rounded-lg bg-muted/45 p-3 text-xs leading-5 text-muted-foreground">
            {formatArgs(tool.arguments || "")}
          </pre>
        ) : null}
        {showResult ? (
          <ToolOutput key={JSON.stringify([sessionID, tool.result_id, tool.ref, tool.id])} tool={tool} open={open} sessionID={sessionID} />
        ) : null}
        {open ? children : null}
      </div>
    </div>
  );
}

function toolSummary(tool: ToolCallDTO) {
  const args = parseObject(tool.arguments);
  if (tool.name === "remote_terminal" || tool.name === "remote_host") {
    const operation = Object.keys(args || {})[0];
    const failure = tool.status === "error" && parseObject(tool.result)?.error_message;
    if (typeof failure === "string") return [operation, failure].filter(Boolean).join(" · ");
    const payload = operation && args?.[operation];
    if (payload && typeof payload === "object" && "command" in payload && typeof payload.command === "string") return payload.command;
    if (operation) return operation;
  }
  // 只提取能说明操作目标的字段，不把整个参数对象带到折叠行。
  for (const key of ["command", "cmd", "pattern", "query", "filepath", "file_path", "path", "url", "script_path", "title", "task", "description", "reason", "task_action", "attachment_id", "file_id"]) {
    const value = args?.[key];
    if (typeof value === "string" && value.trim()) return value.replace(/\s+/g, " ").trim();
  }
  return (tool.target || "").replace(/\s+/g, " ").trim();
}

function toolState(tool: ToolCallDTO) {
  const failed = tool.status === "error";
  if (failed) return { icon: CircleAlert, label: "失败", tone: "text-destructive", showLabel: true, failed: true };
  if (tool.status === "running") return { icon: LoaderCircle, label: "运行中", tone: "text-primary", showLabel: true, spinning: true };
  if (tool.status === "pending") return { icon: Clock3, label: "等待中", tone: "text-muted-foreground", showLabel: true };
  if (tool.status === "completed") return { icon: Check, label: "已完成", tone: "text-success/75", showLabel: false };
  if (tool.status === "interrupted") return { icon: CircleSlash, label: "执行中断", tone: "text-muted-foreground", showLabel: true };
  if (tool.status === "cancelled") return { icon: CircleSlash, label: "已取消", tone: "text-muted-foreground", showLabel: true };
  return { icon: Circle, label: "状态未知", tone: "text-muted-foreground/60", showLabel: false };
}

function parseObject(value?: string): Record<string, unknown> | undefined {
  if (!value) return undefined;
  try {
    const parsed: unknown = JSON.parse(value);
    return parsed && typeof parsed === "object" && !Array.isArray(parsed) ? parsed as Record<string, unknown> : undefined;
  } catch {
    return undefined;
  }
}

function isAgentDispatchTool(tool: ToolCallDTO) {
  return tool.kind === "agent" || tool.name?.startsWith("ask_fkagent_");
}

function formatArgs(value: string) {
  try {
    return JSON.stringify(JSON.parse(value), null, 2);
  } catch {
    return value;
  }
}

function ToolOutput({ tool, open, sessionID }: { tool: ToolCallDTO; open: boolean; sessionID?: string }) {
  const [saved, setSaved] = useState<string>();
  const [expanded, setExpanded] = useState(false);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const active = useRef<AbortController | null>(null);
  useEffect(() => () => active.current?.abort(), []);
  const raw = saved ?? tool.result ?? "";
  const formatted = useMemo(() => open ? formatArgs(raw) : "", [open, raw]);
  if (!open) return null;

  async function showSaved() {
    if (!sessionID || !tool.result_id || active.current) return;
    const controller = new AbortController();
    active.current = controller;
    setLoading(true);
    setError("");
    try {
      const artifact = await getToolResult(sessionID, tool.result_id, controller.signal);
      if (artifact.id !== tool.result_id || typeof artifact.content !== "string") throw new Error();
      if (!controller.signal.aborted) { setSaved(artifact.content); setExpanded(true); }
    } catch {
      if (!controller.signal.aborted) setError("未能读取归档。可重试，或检查会话记录是否已清理。");
    } finally {
      active.current = null;
      if (!controller.signal.aborted) setLoading(false);
    }
  }

  const archived = Boolean(tool.result_id && saved === undefined);
  const limited = formatted.length > 5000 && !expanded;
  const preview = limited ? formatted.slice(0, 5000).replace(/[\uD800-\uDBFF]$/, "") : formatted;
  const actionClass = "rounded px-1 py-1 text-xs font-medium text-primary underline-offset-4 hover:underline focus-visible:outline-2";
  return <>
    <pre className="max-h-56 overflow-y-auto overflow-x-hidden whitespace-pre-wrap break-words rounded-lg bg-muted/45 p-3 text-xs leading-5 text-foreground">{preview}</pre>
    {archived && sessionID ? <button type="button" className={actionClass} disabled={loading} onClick={showSaved}>
      {loading ? "正在读取…" : `查看已保存的原文${tool.original_chars ? `（${tool.original_chars} 字符）` : ""}`}
    </button> : limited ? <button type="button" className={actionClass} onClick={() => setExpanded(true)}>展开本次结果</button> : null}
    {archived && !sessionID && <p className="text-xs text-muted-foreground">此处仅显示摘要，可在原会话查看归档。</p>}
    {!tool.result_id && /\n\.\.\.\(truncated\)\.\.\.$/.test(raw) && <p className="text-xs text-muted-foreground">这条结果只提供了摘要，记录中没有可打开的归档引用。</p>}
    {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
    {!archived && <CaptureNotice name={tool.name} raw={raw} />}
  </>;
}

function CaptureNotice({ name, raw }: { name: string; raw: string }) {
  if (!["remote_file", "remote_host", "remote_build", "remote_service", "remote_read", "remote_read_many", "remote_info", "remote_info_many", "remote_exec", "remote_service_control", "remote_output_read"].includes(name)) return null;
  const result = parseObject(raw);
  if (!result) return null;
  const entries: Record<string, unknown>[] = (Array.isArray(result.targets) ? result.targets : Array.isArray(result.results) ? result.results : Array.isArray(result.files) ? result.files : [result]);
  let pending = false;
  let snapshot = false;
  let lost = false;
  for (const item of entries) {
    if (!item || typeof item !== "object") continue;
    pending ||= Boolean(item.next_page);
    snapshot ||= Boolean(item.next_page && (item.next_tool === "remote_output_read" || (item.next_tool === "remote_host" && item.next_action === "output")));
    lost ||= Boolean(item.capture_truncated || ((item.detail_truncated || item.truncated) && !item.next_page));
  }
  if (!pending && !lost) return null;
  return <p className="text-xs text-muted-foreground">{pending && "还有后续内容，可让助手继续读取。"}{snapshot && "请在 10 分钟内使用同一 SSH 连接续读。"}{lost && "采集达到上限，超出部分未保存。"}</p>;
}

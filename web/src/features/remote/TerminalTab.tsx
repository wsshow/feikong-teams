import { useEffect, useRef, useState, type FormEvent } from "react";
import { Check, Pencil, Terminal, X } from "lucide-react";
import { APIError, del, put } from "@/api/client";
import { errorMessage } from "@/lib/errors";
import { terminalPath, type TerminalInfo } from "./terminal-api";

export function TerminalTab({
  info, selected, split, showHost, status, onSelect, onInfo, onClose,
}: {
  info: TerminalInfo;
  selected: boolean;
  split: boolean;
  showHost: boolean;
  status: string;
  onSelect: () => void;
  onInfo: (info: TerminalInfo) => void;
  onClose: () => void;
}) {
  const [action, setAction] = useState<"rename" | "close" | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const tab = useRef<HTMLDivElement>(null);
  const trigger = useRef<"rename" | "close">("rename");
  const label = showHost ? `${info.host} · ${info.name}` : info.name;
  const path = terminalPath(info.host, info.id);

  useEffect(() => {
    if (action) tab.current?.scrollIntoView?.({ block: "nearest", inline: "nearest" });
  }, [action]);

  function cancel() {
    setAction(null);
    setError("");
    requestAnimationFrame(() => tab.current?.querySelector<HTMLButtonElement>(`[data-action="${trigger.current}"]`)?.focus());
  }

  async function rename(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    const name = String(new FormData(event.currentTarget).get("name") || "").trim();
    if (!name) {
      setError("请输入终端名称");
      return;
    }
    setBusy(true);
    setError("");
    try {
      onInfo(await put<TerminalInfo>(path, { name }));
      cancel();
    } catch (cause) {
      setError(errorMessage(cause));
    } finally {
      setBusy(false);
    }
  }

  async function close() {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      await del(path);
      onClose();
    } catch (cause) {
      if (cause instanceof APIError && [403, 404, 428].includes(cause.status)) onClose();
      else setError(errorMessage(cause));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div
      ref={tab}
      className="terminal-shell-tab"
      data-selected={selected || split}
      data-terminal-tab={info.id}
      data-editing={Boolean(action)}
      onKeyDown={(event) => {
        if (event.key !== "Escape" || !action || busy) return;
        event.preventDefault();
        event.stopPropagation();
        cancel();
      }}
    >
      {action === "rename" ? (
        <form className="terminal-tab-controls" onSubmit={(event) => void rename(event)}>
          <input
            name="name"
            aria-label={`重命名 ${label}`}
            defaultValue={info.name}
            maxLength={32}
            required
            readOnly={busy}
            autoFocus
            onFocus={(event) => event.currentTarget.select()}
          />
          <button type="submit" aria-label="保存名称" title="保存名称" disabled={busy}>
            <Check size={14} />
          </button>
          <button type="button" aria-label="取消改名" title="取消改名" disabled={busy} onClick={cancel}>
            <X size={14} />
          </button>
        </form>
      ) : action === "close" ? (
        <div className="terminal-tab-controls" role="group" aria-label={`确认关闭 ${label}`}>
          <span title={label}>关闭 {label}{info.task ? " 和助手任务" : ""}？</span>
          <button type="button" aria-label="取消关闭" title="取消关闭" autoFocus disabled={busy} onClick={cancel}>
            <X size={14} />
          </button>
          <button type="button" className="terminal-tab-close" disabled={busy} onClick={() => void close()}>
            {busy ? "关闭中…" : "确认"}
          </button>
        </div>
      ) : (
        <div className="terminal-tab-controls">
          <button
            type="button"
            aria-pressed={selected}
            title={`${info.user}@${info.host} · ${info.name}`}
            onClick={onSelect}
          >
            <Terminal size={14} className="shrink-0" />
            <span>{label}{status}</span>
          </button>
          <button type="button" data-action="rename" aria-label={`重命名 ${label}`} title="重命名终端"
            onClick={() => { trigger.current = "rename"; setAction("rename"); }}>
            <Pencil size={13} />
          </button>
          <button type="button" data-action="close" aria-label={`关闭 ${label}`} title="关闭终端"
            disabled={busy} onClick={() => { trigger.current = "close"; if (info.ended) void close(); else setAction("close"); }}>
            <X size={14} />
          </button>
        </div>
      )}
      {error && <span role="alert" className="terminal-tab-error">{error}</span>}
    </div>
  );
}

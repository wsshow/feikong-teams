import { useEffect, useRef, useState } from "react";
import { get } from "@/api/client";
import { errorMessage } from "@/lib/errors";

interface CommandActivity {
  id: number;
  command: string;
  started_at: number;
  finished: boolean;
  exit_code?: number;
  output: string;
  truncated?: boolean;
}

export function RemoteTerminal({ workspace }: { workspace: { id: string; host_id: string; root: string } }) {
  const [records, setRecords] = useState<CommandActivity[]>();
  const [error, setError] = useState("");
  const viewport = useRef<HTMLDivElement>(null);
  const following = useRef(true);

  useEffect(() => {
    const controller = new AbortController();
    let timer: number;
    let revision = "";
    async function update() {
      try {
        const data = await get<{ revision: string; items: CommandActivity[] | null }>(
          `/api/fkteams/remote/admin/${workspace.id ? "workspaces/"+encodeURIComponent(workspace.id) : "hosts/"+encodeURIComponent(workspace.host_id)}/terminal?after=${encodeURIComponent(revision)}`,
          { signal: controller.signal, cache: "no-store" },
        );
        if (!controller.signal.aborted) {
          revision = data.revision;
          if (data.items) setRecords(data.items);
          setError("");
        }
      } catch (cause) {
        if (!controller.signal.aborted) {
          revision = "";
          setRecords(undefined);
          setError(errorMessage(cause));
        }
      } finally {
        if (!controller.signal.aborted) timer = window.setTimeout(update, document.hidden ? 5000 : 800);
      }
    }
    void update();
    return () => { controller.abort(); window.clearTimeout(timer); };
  }, [workspace.id,workspace.host_id]);

  useEffect(() => {
    if (following.current && viewport.current) viewport.current.scrollTop = viewport.current.scrollHeight;
  }, [records]);

  return <section aria-label="助手命令输出" className="overflow-hidden rounded-xl border">
    <header className="flex flex-wrap items-baseline justify-between gap-2 border-b bg-muted/30 px-4 py-3">
      <h2 className="font-semibold">{workspace.host_id}</h2>
      <span className="break-all font-mono text-sm text-muted-foreground">{workspace.root}</span>
    </header>
    <div ref={viewport} tabIndex={0} aria-label="终端记录" className="h-[min(58vh,36rem)] overflow-auto p-4 font-mono text-sm leading-relaxed"
      onScroll={event => { const el = event.currentTarget; following.current = el.scrollHeight - el.clientHeight - el.scrollTop < 32; }}>
      {error ? <p role="alert" className="text-destructive">{error}</p> :
        !records ? <p role="status">正在读取终端记录…</p> :
        !records.length ? <p role="status" className="text-muted-foreground">等待助手执行命令…</p> :
        <ol className="space-y-5">{records.map(record => <li key={record.id}>
          <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
            <time className="text-xs tabular-nums text-muted-foreground">{new Date(record.started_at).toLocaleTimeString()}</time>
            <code className="min-w-0 whitespace-pre-wrap break-all font-semibold">$ {record.command}</code>
          </div>
          {record.output && <pre className="mt-1 whitespace-pre-wrap break-all">{record.output}</pre>}
          {record.truncated && <p className="text-xs text-muted-foreground">已显示前 8 KiB</p>}
          <p className={record.finished && record.exit_code !== 0 ? "text-xs text-destructive" : "text-xs text-muted-foreground"}>
            {!record.finished ? "执行中" : record.exit_code === undefined ? "退出状态未确认" : `退出码 ${record.exit_code}`}
          </p>
        </li>)}</ol>}
    </div>
  </section>;
}

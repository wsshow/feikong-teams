import { useEffect, useRef, useState } from "react";
import { ArrowRightLeft, ChevronRight, Download, FileText, Folder, FolderOpen, RefreshCcw, Search, Upload } from "lucide-react";
import { Dialog } from "@/components/ui/dialog";
import { HostPasswordLogin } from "./HostPasswordLogin";
import { APIError, get, request } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { errorMessage } from "@/lib/errors";
import { cn } from "@/lib/cn";
import { hostFileURL, readRemoteFile, saveRemoteFile } from "./remote-file-api";

interface Entry { name: string; directory: boolean; size: number; modified: number }
interface Page { entries: Entry[]; next?: string }
function sizeLabel(bytes: number) {
  if (bytes < 1024) return bytes + " B";
  if (bytes < 1048576) return (bytes / 1024).toFixed(1) + " KiB";
  return (bytes / 1048576).toFixed(1) + " MiB";
}

interface DirectoryProps {
  host: string;
  connectionRevision: number;
  selected: string;
  onSelect: (path: string) => void;
  onSync?: (path: string) => void;
}

function DirectoryContents({ host, connectionRevision, path, navigate, onSelect, selected, onSync }:
  DirectoryProps & { path: string; navigate: (dir: string) => void }) {
  const [entries, setEntries] = useState<Entry[]>([]);
  const [cursor, setCursor] = useState("");
  const [next, setNext] = useState("");
  const [filter, setFilter] = useState("");
  const [revision, setRevision] = useState(0);
  const [busy, setBusy] = useState(true);
  const [connecting, setConnecting] = useState(false);
  const [needsConnection, setNeedsConnection] = useState(false);
  const [error, setError] = useState("");
  const [transferError, setTransferError] = useState("");
  const [transferStatus, setTransferStatus] = useState("");
  const [transferring, setTransferring] = useState(false);
  const transfer = useRef<AbortController | null>(null);
  const input = useRef<HTMLInputElement>(null);
  useEffect(() => () => transfer.current?.abort(), []);
  useEffect(() => {
    const controller = new AbortController();
    setBusy(true);
    setError("");
    const args = new URLSearchParams({ path: "/" + path, after: cursor });
    void get<Page>(`/api/fkteams/remote/admin/hosts/${encodeURIComponent(host)}/directory?` + args, { signal: controller.signal })
      .then((page) => {
        if (controller.signal.aborted) return;
        setNeedsConnection(false);
        setEntries((previous) => cursor ? [...previous, ...page.entries] : page.entries);
        setNext(page.next || "");
      }).catch((cause) => {
        if (controller.signal.aborted) return;
        setNeedsConnection(cause instanceof APIError && cause.status === 428);
        setError(errorMessage(cause));
        setEntries([]);
        setNext("");
      }).finally(() => { if (!controller.signal.aborted) setBusy(false); });
    return () => controller.abort();
  }, [host, path, cursor, revision, connectionRevision]);

  function refresh() {
    setCursor("");
    setNext("");
    setEntries([]);
    setRevision((value) => value + 1);
  }

  async function runTransfer(action: (signal: AbortSignal) => Promise<void>) {
    if (transfer.current) return;
    const controller = new AbortController();
    transfer.current = controller;
    setTransferring(true);
    setTransferError("");
    setTransferStatus("");
    try {
      await action(controller.signal);
    } catch (cause) {
      if (!controller.signal.aborted) setTransferError(errorMessage(cause));
    } finally {
      transfer.current = null;
      if (!controller.signal.aborted) setTransferring(false);
    }
  }

  function upload(file: File) {
    void runTransfer(async (signal) => {
      if (file.size > 1024 * 1024) throw new Error("单个文件不能超过 1 MiB。");
      const destination = path ? `/${path}/${file.name}` : "/" + file.name;
      const form = new FormData();
      form.set("path", destination);
      form.set("file", file);
      await request(hostFileURL(host, "/upload"), { method: "POST", body: form, signal });
      if (!signal.aborted) {
        setTransferStatus(`已上传 ${file.name}`);
        refresh();
      }
    });
  }

  const visible = entries.filter((item) => item.name.toLocaleLowerCase().includes(filter.trim().toLocaleLowerCase()))
    .sort((a, b) => Number(b.directory) - Number(a.directory) || a.name.localeCompare(b.name));
  if (needsConnection) return <div className="flex flex-wrap items-center gap-3 py-3">
    <p className="text-sm text-muted-foreground">连接 {host} 后即可浏览此目录。</p>
    <Button onClick={() => setConnecting(true)}>登录服务器</Button>
    <Dialog open={connecting} title={"连接 · " + host} className="max-w-xl" onOpenChange={setConnecting}>
      <HostPasswordLogin id={host} onConnected={() => { setConnecting(false); setNeedsConnection(false); refresh(); }} />
    </Dialog>
  </div>;

  return <div className="min-w-0 space-y-2">
    <div className="flex flex-wrap items-center gap-2">
      <div className="relative min-w-32 flex-1">
        <Search aria-hidden="true" className="pointer-events-none absolute left-3 top-2.5 size-4 text-muted-foreground" />
        <Input className="pl-9" value={filter} aria-label="筛选已加载的文件" placeholder="筛选文件名" onChange={(event) => setFilter(event.target.value)} />
      </div>
      <Button type="button" variant="outline" disabled={busy || transferring || Boolean(error)} onClick={() => input.current?.click()}>
        <Upload className="size-4" />上传文件
      </Button>
      <input type="file" ref={input} hidden onChange={(event) => {
        const file = event.currentTarget.files?.[0];
        event.currentTarget.value = "";
        if (file) upload(file);
      }} />
      <Button type="button" size="icon" variant="outline" aria-label="刷新目录内容" disabled={busy} onClick={refresh}>
        <RefreshCcw className="size-4" />
      </Button>
    </div>
    {transferError && <p role="alert" className="break-all text-sm text-destructive">{transferError}</p>}
    {transferStatus && <p role="status" className="break-all text-sm text-muted-foreground">{transferStatus}</p>}
    <div className="max-h-[28rem] overflow-auto rounded-lg border">
      <div className="sticky top-0 z-10 flex items-center gap-3 border-b bg-card px-3 py-2 text-xs text-muted-foreground">
        <span className="flex-1">文件名称</span><span className="hidden w-40 sm:block">修改时间</span><span className="w-16 text-right">大小</span>
        <span className={cn("text-center", onSync ? "w-16" : "w-8")}>操作</span>
      </div>
      {visible.map((item) => {
        const full = path ? path + "/" + item.name : item.name;
        const Icon = item.directory ? Folder : FileText;
        return (
          <div key={item.name} className={cn("flex min-h-11 items-center border-b pr-3 last:border-b-0 hover:bg-accent",
            !item.directory && selected === full && "bg-accent text-primary")}>
            <button type="button" aria-label={(item.directory ? "进入目录 " : "预览文件 ") + item.name}
              aria-haspopup={item.directory ? undefined : "dialog"}
              className="flex min-h-11 min-w-0 flex-1 items-center gap-3 px-3 text-left text-sm focus-visible:outline-primary"
              onClick={() => item.directory ? navigate(full) : onSelect(full)}>
              <Icon aria-hidden="true" className={cn("size-4 shrink-0", item.directory ? "text-primary" : "text-muted-foreground")} />
              <span className="min-w-0 flex-1 break-all">{item.name}</span>
              <span className="hidden w-40 shrink-0 text-xs tabular-nums text-muted-foreground sm:block">{item.modified > 0 ? new Date(item.modified * 1000).toLocaleString() : "—"}</span>
              <span className="flex w-16 shrink-0 justify-end text-xs tabular-nums text-muted-foreground">
                {item.directory ? <ChevronRight aria-hidden="true" className="size-4" /> : sizeLabel(item.size)}
              </span>
            </button>
            <div className={cn("flex shrink-0 justify-end", onSync ? "w-16" : "w-8")}>
              {!item.directory && <>
                <Button size="icon" variant="ghost" className="size-8" disabled={transferring}
                  aria-label={`下载 ${item.name}`} title="下载文件" onClick={() => void runTransfer(async (signal) => {
                    const blob = await readRemoteFile(host, full, signal);
                    if (!signal.aborted) saveRemoteFile(blob, full);
                  })}>
                  <Download className="size-4" />
                </Button>
                {onSync && <Button size="icon" variant="ghost" className="size-8" aria-haspopup="dialog"
                  aria-label={`同步 ${item.name}`} title="同步到服务器" onClick={() => onSync(full)}>
                  <ArrowRightLeft className="size-4" />
                </Button>}
              </>}
            </div>
          </div>
        );
      })}
      {error ? <p role="alert" className="px-3 py-4 text-sm text-destructive">{error}</p>
        : busy ? <p role="status" className="p-3 text-sm text-muted-foreground">正在读取目录…</p>
        : !visible.length && <p className="px-3 py-5 text-sm text-muted-foreground">{filter ? "没有匹配的条目。" : "此目录中没有可浏览的文件或文件夹。"}</p>}
    </div>
    {next && <Button type="button" variant="outline" disabled={busy} onClick={() => setCursor(next)}>加载更多</Button>}
  </div>;
}

export function DirectoryBrowser(props: DirectoryProps) {
  const [path, setPath] = useState("");
  function navigate(next: string) { setPath(next); props.onSelect(""); }
  const parts = path ? path.split("/") : [];
  return <section aria-label="目录浏览" className="min-w-0 space-y-3">
    <nav aria-label="当前目录" className="flex flex-wrap items-center gap-1 text-sm">
      <Button type="button" variant="ghost" size="sm" onClick={() => navigate("")}><FolderOpen className="size-4 text-primary" />根目录</Button>
      {parts.map((part, index) => <span key={index} className="inline-flex min-w-0 items-center">
        <ChevronRight className="size-3 shrink-0" />
        <Button type="button" variant="ghost" size="sm" className="h-auto min-h-8 break-all" onClick={() => navigate(parts.slice(0, index + 1).join("/"))}>{part}</Button>
      </span>)}
    </nav>
    <DirectoryContents key={JSON.stringify([props.host, path, props.connectionRevision])} {...props} path={path} navigate={navigate} />
  </section>;
}

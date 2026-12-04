import { useEffect, useState } from "react";
import { ChevronRight, FileText, Folder, FolderOpen, RefreshCcw, Search } from "lucide-react";
import { Dialog } from "@/components/ui/dialog";
import { MissingRootDialog, missingRootTarget } from "./MissingRootDialog";
import { HostPasswordLogin } from "./HostPasswordLogin";
import { APIError, get } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { errorMessage } from "@/lib/errors";
import { cn } from "@/lib/cn";

interface Entry { name: string; directory: boolean; size: number; modified: number }
interface Page { entries: Entry[]; next?: string }
function sizeLabel(bytes: number) {
  if (bytes < 1024) return bytes + " B";
  if (bytes < 1048576) return (bytes / 1024).toFixed(1) + " KiB";
  return (bytes / 1048576).toFixed(1) + " MiB";
}

function DirectoryContents({workspace, host, root, connectionRevision, path, navigate, select, selected}: {
  workspace?: string; root: string; host:string; connectionRevision:number; path: string; navigate: (dir: string) => void; select: (path: string) => void; selected: string;
}) {
  const [entries, setEntries] = useState<Entry[]>([]);
  const [cursor, setCursor] = useState("");
  const [next, setNext] = useState("");
  const [filter, setFilter] = useState("");
  const [revision, setRevision] = useState(0);
  const [busy, setBusy] = useState(true);
  const [connecting,setConnecting] = useState(false);
  const [needsConnection, setNeedsConnection] = useState(false);
  const [error, setError] = useState("");
  const [missingRoot, setMissingRoot] = useState<ReturnType<typeof missingRootTarget>>(null);
  useEffect(() => {
    const controller = new AbortController();
    setBusy(true);
    setMissingRoot(null);
    setError("");
    const args = new URLSearchParams({path: workspace ? path : "/" + path, after: cursor});
    void get<Page>("/api/fkteams/remote/" + (workspace ? "workspaces/" + encodeURIComponent(workspace) : "admin/hosts/" + encodeURIComponent(host)) + "/directory?" + args, {signal:controller.signal})
      .then(page => {
        if (controller.signal.aborted) return;
        setNeedsConnection(false);
        setEntries(previous => cursor ? [...previous, ...page.entries] : page.entries);
        setNext(page.next || "");
      }).catch(cause => {
        if (controller.signal.aborted) return;
        setMissingRoot(workspace && path === "" ? missingRootTarget(cause, workspace, host, root) : null);
        setNeedsConnection(cause instanceof APIError && cause.status === 428);
        setError(errorMessage(cause));
        setEntries([]);
        setNext("");
      }).finally(() => { if (!controller.signal.aborted) setBusy(false); });
    return () => controller.abort();
  }, [workspace, host, root, path, cursor, revision, connectionRevision]);

  const visible = entries.filter(e => e.name.toLocaleLowerCase().includes(filter.trim().toLocaleLowerCase()))
    .sort((a, b) => Number(b.directory) - Number(a.directory) || a.name.localeCompare(b.name));
  function refresh() {setCursor(""); setNext(""); setEntries([]); setRevision(r => r+1);}
  if (needsConnection) return <div className="flex flex-wrap items-center gap-3 py-3">
    <p className="text-sm text-muted-foreground">连接 {host} 后即可浏览此目录。</p>
    <Button onClick={()=>setConnecting(true)}>登录服务器</Button>
    <Dialog open={connecting} title={"连接 · " + host} className="max-w-xl" onOpenChange={setConnecting}>
      <HostPasswordLogin id={host} onConnected={()=>{setConnecting(false); setNeedsConnection(false); refresh();}}/>
    </Dialog>
  </div>;
  return <div className="min-w-0 space-y-2">
    <div className="flex items-center gap-2">
      <div className="relative min-w-0 flex-1"><Search aria-hidden="true" className="pointer-events-none absolute left-3 top-2.5 size-4 text-muted-foreground"/>
        <Input className="pl-9" value={filter} aria-label="筛选已加载的文件" placeholder="按名称筛选已加载的文件" onChange={e => setFilter(e.target.value)}/></div>
      <Button type="button" size="icon" variant="outline" aria-label="刷新目录内容" disabled={busy} onClick={refresh}><RefreshCcw className="size-4"/></Button>
    </div>
    <div className="max-h-[28rem] overflow-auto rounded-lg border">
      <div className="sticky top-0 flex items-center gap-3 border-b bg-card px-3 py-2 text-xs text-muted-foreground"><span className="flex-1">文件名称</span><span className="hidden w-40 sm:block">修改时间</span><span className="w-16 text-right">大小</span></div>
      {visible.map(item => {
        const full = path ? path + "/" + item.name : item.name;
        const Icon = item.directory ? Folder : FileText;
        return <button type="button" key={item.name} aria-label={(item.directory ? "进入目录 " : "选择文件 ") + item.name}
          aria-pressed={item.directory ? undefined : selected === full}
          className={cn("flex min-h-11 w-full items-center gap-3 border-b px-3 text-left text-sm last:border-b-0 hover:bg-accent focus-visible:outline-primary", !item.directory && selected === full && "bg-accent text-primary")}
          onClick={() => item.directory ? navigate(full) : select(full)}>
          <Icon aria-hidden="true" className={cn("size-4 shrink-0", item.directory ? "text-primary" : "text-muted-foreground")}/>
          <span className="min-w-0 flex-1 break-all">{item.name}</span>
          <span className="hidden w-40 shrink-0 text-xs tabular-nums text-muted-foreground sm:block">{item.modified > 0 ? new Date(item.modified * 1000).toLocaleString() : "—"}</span>
          <span className="flex w-16 shrink-0 justify-end text-xs tabular-nums text-muted-foreground">{item.directory ? <ChevronRight aria-hidden="true" className="size-4"/> : sizeLabel(item.size)}</span>
        </button>;
      })}
      {missingRoot ? <MissingRootDialog target={missingRoot} refresh={refresh}/>
        : error ? <p role="alert" className="px-3 py-4 text-sm text-destructive">{error}</p>
        : busy ? <p role="status" className="p-3 text-sm text-muted-foreground">正在读取目录…</p>
        : !visible.length && <p className="px-3 py-5 text-sm text-muted-foreground">{filter ? "没有匹配的条目。" : "此目录中没有可浏览的文件或文件夹。"}</p>}
    </div>
    {next && <Button type="button" variant="outline" disabled={busy} onClick={() => setCursor(next)}>加载更多</Button>}
  </div>;
}

export function DirectoryBrowser({workspace, host, root, connectionRevision, selected, onSelect}: {workspace?: string; root: string; host:string; connectionRevision:number; selected: string; onSelect: (path: string) => void}) {
  const [path, setPath] = useState("");
  function navigate(next: string) {setPath(next); onSelect("");}
  const parts = path ? path.split("/") : [];
  return <section aria-label="目录浏览" className="min-w-0 space-y-3">
    <nav aria-label="当前目录" className="flex flex-wrap items-center gap-1 text-sm">
      <Button type="button" variant="ghost" size="sm" onClick={() => navigate("")}><FolderOpen className="size-4 text-primary"/>根目录</Button>
      {parts.map((part,i) => <span key={i} className="inline-flex min-w-0 items-center"><ChevronRight className="size-3 shrink-0"/>
        <Button type="button" variant="ghost" size="sm" className="h-auto min-h-8 break-all" onClick={() => navigate(parts.slice(0,i+1).join("/"))}>{part}</Button></span>)}
    </nav>
    <DirectoryContents key={JSON.stringify([workspace, host, root, path])} root={root} connectionRevision={connectionRevision} workspace={workspace} host={host} path={path} selected={selected} select={onSelect} navigate={navigate}/>
  </section>;
}

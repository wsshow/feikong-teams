import { useCallback, useEffect, useRef, useState } from "react";
import { ClipboardList, Download, FolderOpen, RefreshCcw, Server, Terminal } from "lucide-react";
import { DirectoryBrowser } from "./DirectoryBrowser";
import { Choice } from "./RemoteControls";
import { TerminalDesk } from "./TerminalDesk";
import { WorkspaceJobs } from "./WorkspaceJobs";
import { RemoteTextEditor } from "./RemoteTextEditor";
import { OwnerManager } from "./OwnerManager";
import { GrantManager } from "./GrantManager";
import { APIError, get } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Panel, PanelBody, PanelHeader } from "@/components/ui/panel";
import { authExpiredEvent, authRestoredEvent } from "@/lib/auth-session";
import { errorMessage } from "@/lib/errors";

interface Workspace {
  id: string;
  host_id: string;
  root: string;
}

function RemoteFileDialog({ workspace, name, onClose, onNeedsConnection, onJobSubmitted }: {
  workspace: Omit<Workspace, "id"> & { id?: string };
  name: string;
  onClose: () => void;
  onNeedsConnection: () => void;
  onJobSubmitted: () => void;
}) {
  const target = workspace.id
    ? "workspaces/" + encodeURIComponent(workspace.id)
    : "admin/hosts/" + encodeURIComponent(workspace.host_id);
  const query = new URLSearchParams({ path: workspace.id ? name : "/" + name });
  const url = `/api/fkteams/remote/${target}/file?${query}`;
  const download = useRef<AbortController | null>(null);
  const [downloading, setDownloading] = useState(false);
  const [downloadError, setDownloadError] = useState("");
  const [preview, setPreview] = useState<{ text: string } | { unsupported: string } | { error: string }>();
  const readFile = useCallback(async (signal: AbortSignal) => {
    const response = await fetch(url, { credentials: "same-origin", signal });
    if (!response.ok) {
      if (response.status === 428 && !signal.aborted) onNeedsConnection();
      const body = await response.json().catch(() => null);
      throw new APIError(errorMessage(body?.message, "无法读取文件"), response.status);
    }
    return response.blob();
  }, [url, onNeedsConnection]);

  useEffect(() => () => download.current?.abort(), []);
  useEffect(() => {
    if (workspace.id) return;
    const controller = new AbortController();
    const { signal } = controller;
    async function load() {
      try {
        const blob = await readFile(signal);
        const data = await blob.arrayBuffer();
        if (signal.aborted) return;
        try {
          const text = new TextDecoder("utf-8", { fatal: true }).decode(data);
          setPreview(text.includes("\0") ? { unsupported: "此文件不支持文本预览。" } : { text });
        } catch {
          setPreview({ unsupported: "此文件不支持文本预览。" });
        }
      } catch (cause) {
        if (signal.aborted) return;
        setPreview(cause instanceof APIError && cause.status === 413
          ? { unsupported: "文件过大，不支持预览。" }
          : { error: errorMessage(cause) });
      }
    }
    void load();
    return () => controller.abort();
  }, [workspace.id, readFile]);

  async function saveFile() {
    if (download.current) return;
    const controller = new AbortController();
    download.current = controller;
    setDownloading(true);
    setDownloadError("");
    try {
      const blob = await readFile(controller.signal);
      if (controller.signal.aborted) return;
      const href = URL.createObjectURL(blob);
      const link = document.createElement("a");
      link.href = href;
      link.download = name.split("/").pop() || "download";
      link.click();
      window.setTimeout(() => URL.revokeObjectURL(href), 1000);
    } catch (cause) {
      if (!controller.signal.aborted) setDownloadError(errorMessage(cause));
    } finally {
      download.current = null;
      if (!controller.signal.aborted) setDownloading(false);
    }
  }

  return (
    <Dialog open title="文件预览" onOpenChange={onClose} footer={
      <div className="flex flex-wrap items-center justify-end gap-3">
        {downloadError && <p role="alert" className="mr-auto text-sm text-destructive">{downloadError}</p>}
        <Button type="button" variant="outline" disabled={downloading} onClick={() => void saveFile()}>
          <Download className="size-4" />{downloading ? "正在读取…" : "下载文件"}
        </Button>
      </div>
    }>
      <p className="mb-3 break-all text-sm font-medium">{name}</p>
      {workspace.id ? (
        <RemoteTextEditor workspace={workspace.id} path={name} onNeedsConnection={onNeedsConnection} onJobSubmitted={onJobSubmitted} />
      ) : !preview ? (
        <p role="status" className="text-sm text-muted-foreground">正在读取文件…</p>
      ) : "unsupported" in preview ? (
        <p role="status" className="text-sm text-muted-foreground">{preview.unsupported}</p>
      ) : "error" in preview ? (
        <p role="alert" className="text-sm text-destructive">{preview.error}</p>
      ) : (
        <pre aria-label="文件内容" className="max-h-96 overflow-auto whitespace-pre-wrap break-words rounded-md bg-muted p-3 text-sm">{preview.text}</pre>
      )}
    </Dialog>
  );
}

function WorkspaceFiles({ workspace, setup, onJobSubmitted }: {
  workspace: Omit<Workspace, "id"> & { id?: string };
  setup?: () => void;
  onJobSubmitted: () => void;
}) {
  const [connectionRevision, setConnectionRevision] = useState(0);
  const requestConnection = useCallback(() => setConnectionRevision((value) => value + 1), []);
  const [name, setName] = useState("");
  return (
    <div className="space-y-4">
      {setup && (
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="min-w-0">
            <h2 className="text-lg font-semibold">工作空间文件</h2>
            <p className="mt-1 flex items-center gap-2 break-all text-sm text-muted-foreground">
              <Server className="size-4 shrink-0" />{workspace.host_id} · {workspace.root}
            </p>
          </div>
          <Button variant="outline" size="sm" type="button" onClick={setup}>连接设置</Button>
        </div>
      )}
      <DirectoryBrowser root={workspace.root} connectionRevision={connectionRevision} workspace={workspace.id}
        host={workspace.host_id} selected={name} onSelect={setName} />
      {name && (
        <RemoteFileDialog key={name} workspace={workspace} name={name} onClose={() => setName("")}
          onNeedsConnection={requestConnection} onJobSubmitted={onJobSubmitted} />
      )}
    </div>
  );
}

type Result = { items: Workspace[] } | { error: string } | null;

export function RemotePanel() {
  const [host,setHost]=useState("");
  const [connected,setConnected]=useState<string[]>([]);
 const [selected, setSelected] = useState("");
  const [result, setResult] = useState<Result>(null);
  const [authenticated, setAuthenticated] = useState(false);
  const [jobsRevision, setJobsRevision] = useState(0);
  const refreshJobs = () => setJobsRevision(value => value + 1);
  const [view, setView] = useState<"hosts" | "files" | "jobs" | "terminal">("hosts");
  const [visitedTerminal, setVisitedTerminal] = useState(false);
  const [settings, setSettings] = useState<{section:string; host?:string}>();
  const [hostRevision,setHostRevision] = useState(0);
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    setResult(null);
    const expire = () => {
      controller.abort();
      setAuthenticated(false);setHost("");setConnected([]);setSelected("");
      setSettings(undefined);
      setResult({ error: "请重新登录非空小队，查看已授权的远程工作空间。" });
    };
    const refresh = () => setRevision((value) => value + 1);
    window.addEventListener(authExpiredEvent, expire);
    window.addEventListener(authRestoredEvent, refresh);
    void get<Workspace[]>("/api/fkteams/remote/workspaces", {
      signal: controller.signal,
      authFailure: "ignore",
    }).then((items) => {
      if (!controller.signal.aborted) { setAuthenticated(true); setResult({ items }); }
    }).catch((error: unknown) => {
      if (!controller.signal.aborted) { setAuthenticated(false); setSettings(undefined); setResult({ error: errorMessage(error) }); }
    });
    return () => {
      controller.abort();
      window.removeEventListener(authExpiredEvent, expire);
      window.removeEventListener(authRestoredEvent, refresh);
    };
  }, [revision]);

  useEffect(()=>{
    if(!authenticated || (view!=="files" && view!=="terminal"))return;
    const controller=new AbortController();
    void get<string[]>("/api/fkteams/remote/admin/connected-hosts",{signal:controller.signal})
      .then(ids=>{if(!controller.signal.aborted)setConnected(ids);})
      .catch(()=>{if(!controller.signal.aborted)setConnected([]);});
    return ()=>controller.abort();
  },[view,authenticated,revision]);
  const activeHost=host || (!selected ? connected[0] : "");
  const hostPicker=connected.length>1 && <div className="mb-4 max-w-sm"><Choice label="服务器" options={connected} value={activeHost} onChange={id=>{setSelected("");setHost(id);}}/></div>;
  const spaces = result && "items" in result ? result.items : [];
  const activeSpace = spaces.find(space => space.id === selected) ?? spaces[0];
  return (
    <div className="h-full overflow-auto p-3 sm:p-6">
      <Panel className="mx-auto max-w-6xl">
        <PanelHeader className="flex flex-wrap items-center justify-between gap-3">
          <h1 className="text-xl font-semibold">远程</h1>
          <Button variant="outline" disabled={result === null} onClick={() => {
            if(view === "jobs" && authenticated) refreshJobs();
            else {setHostRevision(n=>n+1); setRevision(n=>n+1);}
          }}><RefreshCcw className="size-4"/>刷新</Button>
        </PanelHeader>
        <PanelBody aria-busy={result === null}>
          {authenticated && <nav aria-label="远程工作区视图" className="mb-5 flex flex-wrap gap-1 border-b pb-3">
            <Button className="px-2 sm:px-4" variant={view === "hosts" ? "secondary" : "ghost"} aria-pressed={view === "hosts"} onClick={() => setView("hosts")}><Server className="size-4"/>SSH 连接</Button>
            <Button className="px-2 sm:px-4" variant={view === "files" ? "secondary" : "ghost"} aria-pressed={view === "files"} onClick={() => setView("files")}><FolderOpen className="size-4"/>文件浏览</Button>
            <Button className="px-2 sm:px-4" variant={view === "jobs" ? "secondary" : "ghost"} aria-pressed={view === "jobs"} onClick={() => setView("jobs")}><ClipboardList className="size-4"/>作业记录</Button>
            <Button className="px-2 sm:px-4" variant={view === "terminal" ? "secondary" : "ghost"} aria-pressed={view === "terminal"} onClick={() => {setVisitedTerminal(true);setView("terminal");}}><Terminal className="size-4"/>终端</Button>
          </nav>}
          {!authenticated && (result && "error" in result ? <p role="alert">{result.error}</p> : <p role="status">正在加载远程连接…</p>)}
          {authenticated && (view === "hosts" || settings) && <OwnerManager key={hostRevision}
            externalSection={settings?.section} initialHost={settings?.host} onDismiss={()=>setSettings(undefined)}
            onChanged={()=>setRevision(n=>n+1)}
            onOpenHost={id=>{setSettings(undefined);setHost(id);setView("files");}}
            onOpen={id=>{setSettings(undefined); setHost("");setSelected(id); setView("files"); setRevision(n=>n+1);}}/>}
          {authenticated && view==="files" && <>
          {activeHost ? <>{hostPicker}<WorkspaceFiles key={"host:"+activeHost} workspace={{host_id:activeHost,root:"/"}} onJobSubmitted={refreshJobs}/></> : result === null ? <p role="status">正在读取工作空间…</p> : "error" in result ? <p role="alert">{result.error}</p>
            : result.items.length === 0 ? <div role="status" className="rounded-xl border border-dashed bg-muted/20 px-4 py-8 text-center">
                <FolderOpen aria-hidden="true" className="mx-auto h-6 w-6 text-muted-foreground" />
                <h2 className="mt-2 font-semibold">尚未选择服务器</h2>
                <p className="mt-1 text-sm text-muted-foreground">连接服务器即可浏览文件。</p>
                <Button className="mt-4" onClick={() => setView("hosts")}>选择服务器</Button>
              </div>
            : activeSpace && <div className="space-y-5">
                <div className="max-w-sm"><Choice label="当前工作空间" options={spaces.map(w => w.id)} value={activeSpace.id} onChange={setSelected}/></div>
                <WorkspaceFiles key={activeSpace.id} workspace={activeSpace} onJobSubmitted={refreshJobs}
                  setup={() => setSettings({section:"编辑",host:activeSpace.host_id})}/>
              </div>}
        {result && "items" in result && <GrantManager onChanged={() => setRevision((value) => value + 1)} />}
          </>}
        {authenticated && visitedTerminal && <TerminalDesk spaces={spaces} hosts={connected} preferred={activeHost} visible={view === "terminal"} connect={() => setView("hosts")}/>}
        {authenticated && view === "jobs" && <WorkspaceJobs refreshKey={jobsRevision} />}
        </PanelBody>
      </Panel>
    </div>
  );
}

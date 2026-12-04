import { useEffect, useRef, useState } from "react";
import { ClipboardList, Download, FileText, FolderOpen, RefreshCcw, Server, Terminal } from "lucide-react";
import { DirectoryBrowser } from "./DirectoryBrowser";
import { Choice, Disclosure } from "./RemoteControls";
import { TerminalDesk } from "./TerminalDesk";
import { RemoteTerminal } from "./RemoteTerminal";
import { WorkspaceJobs } from "./WorkspaceJobs";
import { RemoteTextEditor } from "./RemoteTextEditor";
import { OwnerManager } from "./OwnerManager";
import { GrantManager } from "./GrantManager";
import { get } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Panel, PanelBody, PanelHeader } from "@/components/ui/panel";
import { authExpiredEvent, authRestoredEvent } from "@/lib/auth-session";
import { errorMessage } from "@/lib/errors";

interface Workspace {
  id: string;
  host_id: string;
  root: string;
}

function WorkspaceFiles({ workspace, setup, onJobSubmitted }: { workspace: Omit<Workspace,"id"> & {id?:string}; setup: () => void; onJobSubmitted: () => void }) {
  const [connectionRevision, setConnectionRevision] = useState(0);
  const requestConnection = () => setConnectionRevision(value => value + 1);
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
 const [preview,setPreview]=useState<string>();
  const [error, setError] = useState("");
  const active = useRef<AbortController | null>(null);
  useEffect(() => () => active.current?.abort(), []);
  function selectFile(path: string) {
    if (path !== name) {
      active.current?.abort();
      active.current=null;setBusy(false);setPreview(undefined);setError("");
    }
    setName(path);
  }
  async function readFile(previewText=false) {
    if (!name || active.current) return;
    const controller = new AbortController();
    active.current = controller;
    setBusy(true);
    setError("");
    try {
      const query = new URLSearchParams({ path: workspace.id || name.startsWith("/") ? name : "/"+name });
 const target=workspace.id ? "workspaces/"+encodeURIComponent(workspace.id) : "admin/hosts/"+encodeURIComponent(workspace.host_id);
      const response = await fetch(`/api/fkteams/remote/${target}/file?${query}`, {
        credentials: "same-origin", signal: controller.signal,
      });
      if (!response.ok) {
        if (response.status === 428) requestConnection();
        const body = await response.json().catch(() => null);
        throw new Error(errorMessage(body?.message, "下载失败，请检查工作空间授权和连接状态"));
      }
      const blob = await response.blob();
      if (controller.signal.aborted) return;
      if(previewText){
        const data = new Uint8Array(await blob.arrayBuffer());
        if(controller.signal.aborted)return;
        if(data.includes(0))throw new Error("此文件无法作为 UTF-8 文本预览");
        try {setPreview(new TextDecoder("utf-8",{fatal:true}).decode(data));}
        catch {throw new Error("此文件无法作为 UTF-8 文本预览");}
        return;
      }
      const url = URL.createObjectURL(blob);
      const link = document.createElement("a");
      link.href = url;
      link.download = name.split("/").pop() || "download";
      link.click();
      window.setTimeout(() => URL.revokeObjectURL(url), 1000);
    } catch (cause) {
      if (!controller.signal.aborted) setError(errorMessage(cause));
    } finally {
      if(active.current===controller){active.current = null;setBusy(false);}
    }
  }
  return <div className="space-y-4">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <div className="min-w-0"><h2 className="text-lg font-semibold">{workspace.id ? "工作空间文件" : "服务器文件"}</h2><p className="mt-1 flex items-center gap-2 break-all text-sm text-muted-foreground"><Server className="size-4 shrink-0"/>{workspace.host_id} · {workspace.root}</p></div>
      <Button variant="outline" size="sm" type="button" onClick={setup}>连接设置</Button>
    </div>
    <DirectoryBrowser root={workspace.root} connectionRevision={connectionRevision} workspace={workspace.id} host={workspace.host_id} selected={name} onSelect={selectFile}/>
    <Disclosure title="按路径打开文件"><label className="grid gap-1 text-sm">{workspace.id ? "工作空间内的相对路径" : "服务器上的绝对路径"}<Input placeholder={workspace.id ? "例如 docs/README.md" : "例如 /srv/project/README.md"} value={name} onChange={e => selectFile(e.target.value)}/></label></Disclosure>
    {name && <section aria-label="文件操作" className="space-y-3 rounded-xl border p-4">
      <header className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="flex min-w-0 items-center gap-2 break-all font-medium"><FileText className="size-4 shrink-0 text-primary"/>{name}</h3>
        <Button type="button" variant="outline" disabled={busy} onClick={() => void readFile()}><Download className="size-4"/>{busy ? "正在读取…" : "下载文件"}</Button>
      </header>
      {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
      {workspace.id ? <RemoteTextEditor key={name} workspace={workspace.id} path={name} onNeedsConnection={requestConnection} onJobSubmitted={onJobSubmitted}/> : <><Button type="button" variant="outline" disabled={busy} onClick={()=>void readFile(true)}>打开文本</Button>{preview!==undefined && <pre className="max-h-96 overflow-auto whitespace-pre-wrap break-words rounded-md bg-muted p-3 text-sm">{preview}</pre>}</>}
    </section>}
  </div>;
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
          {activeHost ? <>{hostPicker}<WorkspaceFiles key={"host:"+activeHost} workspace={{host_id:activeHost,root:"/"}} setup={()=>setSettings({section:"编辑",host:activeHost})} onJobSubmitted={refreshJobs}/></> : result === null ? <p role="status">正在读取工作空间…</p> : "error" in result ? <p role="alert">{result.error}</p>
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
        {authenticated && visitedTerminal && <TerminalDesk hosts={connected} preferred={activeHost} visible={view === "terminal"} connect={() => setView("hosts")}/>}
        {authenticated && view === "terminal" && activeSpace && <Disclosure title="工作空间命令记录">
          <Choice label="工作空间" options={spaces.map(w => w.id)} value={activeSpace.id} onChange={setSelected}/>
          <RemoteTerminal key={activeSpace.id} workspace={activeSpace}/>
        </Disclosure>}
        {authenticated && view === "jobs" && <WorkspaceJobs refreshKey={jobsRevision} />}
        </PanelBody>
      </Panel>
    </div>
  );
}

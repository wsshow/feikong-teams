import { useEffect, useRef, useState } from "react";
import { ArrowLeft, ClipboardList, Download, FileText, FolderOpen, RefreshCcw, Server, Settings2 } from "lucide-react";
import { DirectoryBrowser } from "./DirectoryBrowser";
import { Choice, Disclosure } from "./RemoteControls";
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

function WorkspaceFiles({ workspace, setup, needsIdentity, onJobSubmitted }: { workspace: Workspace; setup: () => void; needsIdentity: boolean; onJobSubmitted: () => void }) {
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const active = useRef<AbortController | null>(null);
  useEffect(() => () => active.current?.abort(), []);
  function selectFile(path: string) {
    if (path !== name) {
      active.current?.abort();
      setError("");
    }
    setName(path);
  }
  async function download() {
    if (!name || active.current) return;
    const controller = new AbortController();
    active.current = controller;
    setBusy(true);
    setError("");
    try {
      const query = new URLSearchParams({ path: name });
      const response = await fetch(`/api/fkteams/remote/workspaces/${encodeURIComponent(workspace.id)}/file?${query}`, {
        credentials: "same-origin", signal: controller.signal,
      });
      if (!response.ok) {
        const body = await response.json().catch(() => null);
        throw new Error(errorMessage(body?.message, "下载失败，请检查工作空间授权和连接状态"));
      }
      const blob = await response.blob();
      if (controller.signal.aborted) return;
      const url = URL.createObjectURL(blob);
      const link = document.createElement("a");
      link.href = url;
      link.download = name.split("/").pop() || "download";
      link.click();
      window.setTimeout(() => URL.revokeObjectURL(url), 1000);
    } catch (cause) {
      if (!controller.signal.aborted) setError(errorMessage(cause));
    } finally {
      active.current = null;
      if (!controller.signal.aborted) setBusy(false);
    }
  }
  return <div className="space-y-4">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <div className="min-w-0"><h2 className="text-lg font-semibold">工作空间文件</h2><p className="mt-1 flex items-center gap-2 break-all text-sm text-muted-foreground"><Server className="size-4 shrink-0"/>{workspace.host_id} · {workspace.root}</p></div>
      <Button variant="outline" size="sm" type="button" onClick={setup}>设置读取身份</Button>
    </div>
    {needsIdentity ? <p role="status" className="rounded-lg border p-4 text-sm">工作空间已可见。首次浏览文件前，请为 {workspace.host_id} 配置 SSH 读取身份。</p> :
      <DirectoryBrowser workspace={workspace.id} selected={name} onSelect={selectFile}/>}
    <Disclosure title="按路径打开文件"><label className="grid gap-1 text-sm">工作空间内的相对路径<Input placeholder="例如 docs/README.md" value={name} onChange={e => selectFile(e.target.value)}/></label></Disclosure>
    {name && <section aria-label="文件操作" className="space-y-3 rounded-xl border p-4">
      <header className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="flex min-w-0 items-center gap-2 break-all font-medium"><FileText className="size-4 shrink-0 text-primary"/>{name}</h3>
        <Button type="button" variant="outline" disabled={busy} onClick={() => void download()}><Download className="size-4"/>{busy ? "正在读取…" : "下载文件"}</Button>
      </header>
      {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
      <RemoteTextEditor key={name} workspace={workspace.id} path={name} onJobSubmitted={onJobSubmitted}/>
    </section>}
  </div>;
}

type Result = { items: Workspace[] } | { error: string } | null;

export function RemotePanel() {
  const [selected, setSelected] = useState("");
  const [result, setResult] = useState<Result>(null);
  const [authenticated, setAuthenticated] = useState(false);
  const [jobsRevision, setJobsRevision] = useState(0);
  const refreshJobs = () => setJobsRevision(value => value + 1);
  const [view, setView] = useState<"files" | "jobs">("files");
  const [managing, setManaging] = useState(false);
  const [identityHost, setIdentityHost] = useState("");
  const [missingIdentity, setMissingIdentity] = useState("");
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    setResult(null);
    const expire = () => {
      controller.abort();
      setAuthenticated(false);
      setManaging(false);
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
      if (!controller.signal.aborted) { setAuthenticated(false); setManaging(false); setResult({ error: errorMessage(error) }); }
    });
    return () => {
      controller.abort();
      window.removeEventListener(authExpiredEvent, expire);
      window.removeEventListener(authRestoredEvent, refresh);
    };
  }, [revision]);

  const spaces = result && "items" in result ? result.items : [];
  const activeSpace = spaces.find(space => space.id === selected) ?? spaces[0];
  return (
    <div className="h-full overflow-auto p-3 sm:p-6">
      <Panel className="mx-auto max-w-6xl">
        <PanelHeader className="flex flex-wrap items-center justify-between gap-3">
          <h1 className="text-xl font-semibold">{managing ? "远程设置" : "远程"}</h1>
          <div className="flex flex-wrap gap-2">
            {!managing && <Button variant="outline" disabled={result === null} onClick={authenticated && view === "jobs" ? refreshJobs : () => setRevision((value) => value + 1)}>
              <RefreshCcw className="h-4 w-4" aria-hidden="true" />刷新
            </Button>}
            {authenticated && (managing || (result && "items" in result && result.items.length > 0)) && <Button variant="outline" onClick={() => {setIdentityHost(""); setManaging(!managing);}}>
              {managing ? <><ArrowLeft className="h-4 w-4" />返回工作空间</> : <><Settings2 className="h-4 w-4" />远程设置</>}
            </Button>}
          </div>
        </PanelHeader>
        <PanelBody hidden={managing} aria-busy={result === null}>
          {authenticated && <nav aria-label="远程工作区视图" className="mb-5 flex gap-2 border-b pb-3">
            <Button variant={view === "files" ? "secondary" : "ghost"} aria-pressed={view === "files"} onClick={() => setView("files")}><FolderOpen className="size-4"/>文件浏览</Button>
            <Button variant={view === "jobs" ? "secondary" : "ghost"} aria-pressed={view === "jobs"} onClick={() => setView("jobs")}><ClipboardList className="size-4"/>作业记录</Button>
          </nav>}
          <div hidden={authenticated && view !== "files"}>
          {result === null ? <p role="status">正在读取工作空间…</p>
            : "error" in result ? <p role="alert">{result.error}</p>
            : result.items.length === 0 ? <div role="status" className="rounded-xl border border-dashed bg-muted/20 px-4 py-8 text-center">
                <FolderOpen aria-hidden="true" className="mx-auto h-6 w-6 text-muted-foreground" />
                <h2 className="mt-2 font-semibold">暂无可访问的工作空间</h2>
                <p className="mt-1 text-sm text-muted-foreground">选择服务器上的目录，即可添加到这里。</p>
                <Button className="mt-4" onClick={() => {setIdentityHost(""); setManaging(true);}}>设置工作空间</Button>
              </div>
            : activeSpace && !managing && <div className="space-y-5">
                <div className="max-w-sm"><Choice label="当前工作空间" options={spaces.map(w => w.id)} value={activeSpace.id} onChange={setSelected}/></div>
                <WorkspaceFiles key={activeSpace.id} workspace={activeSpace} onJobSubmitted={refreshJobs} needsIdentity={activeSpace.host_id === missingIdentity}
                  setup={() => {setIdentityHost(activeSpace.host_id); setManaging(true);}}/>
              </div>}
        {result && !managing && "items" in result && <GrantManager onChanged={() => setRevision((value) => value + 1)} />}
          </div>
        {authenticated && !managing && view === "jobs" && <WorkspaceJobs refreshKey={jobsRevision} />}
        </PanelBody>
        {authenticated && managing && <PanelBody><OwnerManager initialHost={identityHost} onIdentitySaved={host => setMissingIdentity(previous => previous === host ? "" : previous)} onOpen={(id, missingHost) => {setView("files"); setMissingIdentity(missingHost || ""); setSelected(id); setManaging(false); setRevision(value => value + 1);}} onChanged={() => setRevision(value => value + 1)} /></PanelBody>}
      </Panel>
    </div>
  );
}

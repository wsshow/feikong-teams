import { useEffect, useRef, useState } from "react";
import { ArrowLeft, FolderOpen, RefreshCcw, Settings2 } from "lucide-react";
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

function WorkspaceDownload({ workspace }: { workspace: Workspace }) {
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const active = useRef<AbortController | null>(null);
  useEffect(() => () => active.current?.abort(), []);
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
  return <form className="mt-4 space-y-2 border-t pt-4" onSubmit={(event) => { event.preventDefault(); void download(); }}>
    <label className="block text-sm font-medium" htmlFor="remote-file">从 {workspace.id} 下载文件</label>
    <div className="flex flex-wrap items-center gap-2">
      <Input id="remote-file" className="min-w-40 flex-1" placeholder="工作空间内的相对路径" required value={name} onChange={(event) => setName(event.target.value)} />
      <Button type="submit" disabled={busy || !name} className="min-h-11">{busy ? "正在读取…" : "下载"}</Button>
    </div>
    {error && <p role="alert" className="text-sm">{error}</p>}
    <RemoteTextEditor key={name} workspace={workspace.id} path={name} />
  </form>;
}

type Result = { items: Workspace[] } | { error: string } | null;

export function RemotePanel() {
  const [selected, setSelected] = useState("");
  const [result, setResult] = useState<Result>(null);
  const [authenticated, setAuthenticated] = useState(false);
  const [managing, setManaging] = useState(false);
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

  return (
    <div className="h-full overflow-auto p-3 sm:p-6">
      <Panel className="mx-auto max-w-6xl">
        <PanelHeader className="flex flex-wrap items-center justify-between gap-3">
          <h1 className="text-xl font-semibold">{managing ? "远程设置" : "远程"}</h1>
          <div className="flex flex-wrap gap-2">
            {!managing && <Button variant="outline" disabled={result === null} onClick={() => setRevision((value) => value + 1)}>
              <RefreshCcw className="h-4 w-4" aria-hidden="true" />刷新
            </Button>}
            {authenticated && (managing || (result && "items" in result && result.items.length > 0)) && <Button variant="outline" onClick={() => setManaging(!managing)}>
              {managing ? <><ArrowLeft className="h-4 w-4" />返回工作空间</> : <><Settings2 className="h-4 w-4" />远程设置</>}
            </Button>}
          </div>
        </PanelHeader>
        <PanelBody hidden={managing} aria-busy={result === null}>
          {result === null ? <p role="status">正在读取工作空间…</p>
            : "error" in result ? <p role="alert">{result.error}</p>
            : result.items.length === 0 ? <div role="status" className="rounded-xl border border-dashed bg-muted/20 px-4 py-8 text-center">
                <FolderOpen aria-hidden="true" className="mx-auto h-6 w-6 text-muted-foreground" />
                <h2 className="mt-2 font-semibold">暂无可访问的工作空间</h2>
                <p className="mt-1 text-sm text-muted-foreground">先添加远程主机，再为它配置工作空间。</p>
                <Button className="mt-4" onClick={() => setManaging(true)}>管理主机</Button>
              </div>
            : <table className="w-full table-fixed text-left text-sm">
                <caption className="sr-only">已授权的远程工作空间</caption>
                <thead className="text-muted-foreground">
                  <tr>{["工作空间", "主机", "根目录"].map((label) => <th key={label} scope="col" className="pb-3 pr-2 font-medium">{label}</th>)}</tr>
                </thead>
                <tbody>{result.items.map((workspace) => (
                  <tr key={workspace.id} className="border-t align-top">
                    <th scope="row" className="break-all py-3 pr-2 font-medium"><button className="min-h-11 text-left underline underline-offset-4" type="button" aria-label={`从 ${workspace.id} 下载文件`} onClick={() => setSelected(workspace.id)}>{workspace.id}</button></th>
                    <td className="break-all py-3 pr-2">{workspace.host_id}</td>
                    <td className="break-all py-3 font-mono">{workspace.root}</td>
                  </tr>
                ))}</tbody>
              </table>}
          {result && "items" in result && result.items.filter((item) => item.id === selected).map((workspace) => <WorkspaceDownload key={workspace.id} workspace={workspace} />)}
        {result && "items" in result && <GrantManager onChanged={() => setRevision((value) => value + 1)} />}
        {authenticated && <WorkspaceJobs />}
        </PanelBody>
        {authenticated && managing && <PanelBody><OwnerManager onChanged={() => setRevision(value => value + 1)} /></PanelBody>}
      </Panel>
    </div>
  );
}

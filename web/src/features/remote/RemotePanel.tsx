import { useEffect, useState } from "react";
import { RefreshCcw } from "lucide-react";
import { get } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Panel, PanelBody, PanelHeader } from "@/components/ui/panel";
import { authExpiredEvent, authRestoredEvent } from "@/lib/auth-session";
import { errorMessage } from "@/lib/errors";

interface Workspace {
  id: string;
  host_id: string;
  root: string;
}

type Result = { items: Workspace[] } | { error: string } | null;

export function RemotePanel() {
  const [result, setResult] = useState<Result>(null);
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    setResult(null);
    const expire = () => {
      controller.abort();
      setResult({ error: "请重新登录以查看远程资源" });
    };
    const refresh = () => setRevision((value) => value + 1);
    window.addEventListener(authExpiredEvent, expire);
    window.addEventListener(authRestoredEvent, refresh);
    void get<Workspace[]>("/api/fkteams/remote/workspaces", {
      signal: controller.signal,
      authFailure: "ignore",
    }).then((items) => {
      if (!controller.signal.aborted) setResult({ items });
    }).catch((error: unknown) => {
      if (!controller.signal.aborted) setResult({ error: errorMessage(error) });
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
        <PanelHeader className="flex items-center justify-between gap-4">
          <h1 className="text-lg font-semibold">远程资源</h1>
          <Button variant="outline" className="min-h-11" disabled={result === null} onClick={() => setRevision((value) => value + 1)}>
            <RefreshCcw className="h-4 w-4" aria-hidden="true" />刷新
          </Button>
        </PanelHeader>
        <PanelBody aria-busy={result === null}>
          {result === null ? <p role="status">正在读取工作空间…</p>
            : "error" in result ? <p role="alert">{result.error}</p>
            : result.items.length === 0 ? <p role="status">当前账号没有获授权的远程工作空间。</p>
            : <table className="w-full table-fixed text-left text-sm">
                <caption className="sr-only">已授权的远程工作空间</caption>
                <thead className="text-muted-foreground">
                  <tr>{["工作空间", "主机", "根目录"].map((label) => <th key={label} scope="col" className="pb-3 pr-2 font-medium">{label}</th>)}</tr>
                </thead>
                <tbody>{result.items.map((workspace) => (
                  <tr key={workspace.id} className="border-t align-top">
                    <th scope="row" className="break-all py-3 pr-2 font-medium">{workspace.id}</th>
                    <td className="break-all py-3 pr-2">{workspace.host_id}</td>
                    <td className="break-all py-3 font-mono">{workspace.root}</td>
                  </tr>
                ))}</tbody>
              </table>}
        </PanelBody>
      </Panel>
    </div>
  );
}

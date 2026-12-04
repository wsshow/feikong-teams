import { useCallback, useEffect, useRef, useState } from "react";
import { Download, FolderOpen, RefreshCcw, Server, Terminal } from "lucide-react";
import { DirectoryBrowser } from "./DirectoryBrowser";
import { Choice } from "./RemoteControls";
import { TerminalDesk } from "./TerminalDesk";
import { OwnerManager } from "./OwnerManager";
import { APIError, get } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Panel, PanelBody, PanelHeader } from "@/components/ui/panel";
import { authExpiredEvent, authRestoredEvent } from "@/lib/auth-session";
import { FileSyncDialog } from "./FileSyncDialog";
import { readRemoteFile, saveRemoteFile } from "./remote-file-api";
import { errorMessage } from "@/lib/errors";

function RemoteFileDialog({ host, name, onClose, onNeedsConnection }: {
  host: string;
  name: string;
  onClose: () => void;
  onNeedsConnection: () => void;
}) {
  const download = useRef<AbortController | null>(null);
  const [downloading, setDownloading] = useState(false);
  const [downloadError, setDownloadError] = useState("");
  const [preview, setPreview] = useState<{ text: string } | { unsupported: string } | { error: string }>();
  const readFile = useCallback(async (signal: AbortSignal) => {
    try {
      return await readRemoteFile(host, name, signal);
    } catch (cause) {
      if (cause instanceof APIError && cause.status === 428 && !signal.aborted) onNeedsConnection();
      throw cause;
    }
  }, [host, name, onNeedsConnection]);

  useEffect(() => () => download.current?.abort(), []);
  useEffect(() => {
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
  }, [readFile]);

  async function saveFile() {
    if (download.current) return;
    const controller = new AbortController();
    download.current = controller;
    setDownloading(true);
    setDownloadError("");
    try {
      const blob = await readFile(controller.signal);
      if (controller.signal.aborted) return;
      saveRemoteFile(blob, name);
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
      {!preview ? (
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

function RemoteFiles({ host, hosts }: { host: string; hosts: string[] }) {
  const [connectionRevision, setConnectionRevision] = useState(0);
  const requestConnection = useCallback(() => setConnectionRevision((value) => value + 1), []);
  const [name, setName] = useState("");
  const [syncFile, setSyncFile] = useState("");
  return (
    <div className="space-y-4">
      <DirectoryBrowser host={host} connectionRevision={connectionRevision} selected={name} onSelect={setName}
        onSync={hosts.some((item) => item !== host) ? setSyncFile : undefined} />
      {name && (
        <RemoteFileDialog key={name} host={host} name={name} onClose={() => setName("")}
          onNeedsConnection={requestConnection} />
      )}
      {syncFile && <FileSyncDialog host={host} hosts={hosts} name={syncFile} onClose={() => setSyncFile("")} />}
    </div>
  );
}

export function RemotePanel() {
  const [host, setHost] = useState("");
  const [connected, setConnected] = useState<string[]>();
  const [error, setError] = useState("");
  const [view, setView] = useState<"hosts" | "files" | "terminal">("hosts");
  const [visitedTerminal, setVisitedTerminal] = useState(false);
  const [hostRevision, setHostRevision] = useState(0);
  const [revision, setRevision] = useState(0);
  const authenticated = connected !== undefined;
  useEffect(() => {
    const controller = new AbortController();
    const expire = () => {
      controller.abort();
      setHost("");
      setConnected(undefined);
      setError("请重新登录非空小队，查看远程服务器。");
    };
    const refresh = () => setRevision((value) => value + 1);
    window.addEventListener(authExpiredEvent, expire);
    window.addEventListener(authRestoredEvent, refresh);
    void get<string[]>("/api/fkteams/remote/admin/connected-hosts", {
      signal: controller.signal,
      authFailure: "ignore",
    }).then((items) => {
      if (controller.signal.aborted) return;
      setConnected(items);
      setError("");
    }).catch((cause) => {
      if (controller.signal.aborted) return;
      setConnected(undefined);
      setError(errorMessage(cause));
    });
    return () => {
      controller.abort();
      window.removeEventListener(authExpiredEvent, expire);
      window.removeEventListener(authRestoredEvent, refresh);
    };
  }, [revision]);

  const activeHost = host || connected?.[0] || "";
  return (
    <div className="h-full overflow-auto p-3 sm:p-6">
      <Panel className="mx-auto max-w-6xl">
        <PanelHeader className="flex flex-wrap items-center justify-between gap-3">
          <h1 className="text-xl font-semibold">远程</h1>
          <Button variant="outline" disabled={!authenticated && !error} onClick={() => {
            setHostRevision((n) => n + 1);
            setRevision((n) => n + 1);
          }}><RefreshCcw className="size-4" />刷新</Button>
        </PanelHeader>
        <PanelBody aria-busy={!authenticated && !error}>
          {authenticated && <nav aria-label="远程视图" className="mb-5 flex flex-wrap gap-1 border-b pb-3">
            <Button className="px-2 sm:px-4" variant={view === "hosts" ? "secondary" : "ghost"} aria-pressed={view === "hosts"} onClick={() => setView("hosts")}><Server className="size-4" />SSH 连接</Button>
            <Button className="px-2 sm:px-4" variant={view === "files" ? "secondary" : "ghost"} aria-pressed={view === "files"} onClick={() => setView("files")}><FolderOpen className="size-4" />文件浏览</Button>
            <Button className="px-2 sm:px-4" variant={view === "terminal" ? "secondary" : "ghost"} aria-pressed={view === "terminal"} onClick={() => { setVisitedTerminal(true); setView("terminal"); }}><Terminal className="size-4" />终端</Button>
          </nav>}
          {!authenticated && (error ? <p role="alert">{error}</p> : <p role="status">正在加载远程连接…</p>)}
          {authenticated && view === "hosts" && <OwnerManager key={hostRevision}
            onChanged={() => setRevision((n) => n + 1)}
            onOpenHost={(id) => {
              setHost(id);
              setView("files");
              setRevision((n) => n + 1);
            }} />}
          {authenticated && view === "files" && (activeHost ? <>
            {connected.length > 1 && <div className="mb-4 max-w-sm">
              <Choice label="服务器" options={[...new Set([activeHost, ...connected])]} value={activeHost} onChange={setHost} />
            </div>}
            <RemoteFiles key={activeHost} host={activeHost} hosts={connected} />
          </> : <div role="status" className="rounded-xl border border-dashed bg-muted/20 px-4 py-8 text-center">
            <FolderOpen aria-hidden="true" className="mx-auto size-6 text-muted-foreground" />
            <h2 className="mt-2 font-semibold">尚未选择服务器</h2>
            <p className="mt-1 text-sm text-muted-foreground">连接服务器即可浏览文件。</p>
            <Button className="mt-4" onClick={() => setView("hosts")}>选择服务器</Button>
          </div>)}
          {authenticated && visitedTerminal && <TerminalDesk hosts={connected} preferred={activeHost}
            visible={view === "terminal"} connect={() => setView("hosts")} />}
        </PanelBody>
      </Panel>
    </div>
  );
}

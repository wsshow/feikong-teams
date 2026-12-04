import { useEffect, useRef, useState, type FormEvent } from "react";
import { post } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { errorMessage } from "@/lib/errors";
import { hostFileURL } from "./remote-file-api";
import { Choice } from "./RemoteControls";

interface SyncPreview {
  version: string;
  overwrite: boolean;
  identical: boolean;
  size: number;
}

export function FileSyncDialog({ host, hosts, name, onClose }: {
  host: string;
  hosts: string[];
  name: string;
  onClose: () => void;
}) {
  const targets = hosts.filter((item) => item !== host);
  const [targetHost, setTargetHost] = useState(targets[0] ?? "");
  const [targetPath, setTargetPath] = useState("/" + name);
  const [preview, setPreview] = useState<SyncPreview>();
  const [completed, setCompleted] = useState(false);
  const [error, setError] = useState("");
  const active = useRef<AbortController | null>(null);
  const [busy, setBusy] = useState(false);
  useEffect(() => () => active.current?.abort(), []);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (active.current || !targets.includes(targetHost)) return;
    const controller = new AbortController();
    active.current = controller;
    setBusy(true);
    setError("");
    try {
      const result = await post<SyncPreview>(
        hostFileURL(host, "/sync"),
        { path: "/" + name, target_host: targetHost, target_path: targetPath, version: preview?.version },
        { signal: controller.signal },
      );
      if (controller.signal.aborted) return;
      if (preview) setCompleted(true);
      else setPreview(result);
    } catch (cause) {
      if (controller.signal.aborted) return;
      setError(errorMessage(cause));
      setPreview(undefined);
    } finally {
      active.current = null;
      if (!controller.signal.aborted) setBusy(false);
    }
  }
  return (
    <Dialog title="同步到服务器" open onOpenChange={onClose} className="max-w-xl">
      <form className="space-y-4" onSubmit={(event) => void submit(event)}>
        <p className="break-all text-sm text-muted-foreground">{host} · /{name}</p>
        <fieldset disabled={busy || completed} className="space-y-3">
          <Choice label="目标服务器" options={targets} value={targetHost}
            onChange={(value) => { setTargetHost(value); setPreview(undefined); }} />
          <label className="grid gap-1 text-sm">
            目标文件绝对路径
            <Input required value={targetPath}
              onChange={(event) => { setTargetPath(event.target.value); setPreview(undefined); }} />
          </label>
        </fieldset>
        {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
        {completed ? <p role="status" className="text-sm">同步完成。</p> : preview && (
          <p role="status" className="text-sm">
            {preview.identical ? "目标文件内容已一致。" : preview.overwrite
              ? "同步将覆盖目标文件。"
              : "同步将在目标服务器创建文件。"}
          </p>
        )}
        <div className="flex justify-end gap-2">
          <Button type="button" variant="outline" onClick={onClose}>{completed ? "关闭" : "取消"}</Button>
          {!completed && <Button type="submit" variant={preview?.overwrite ? "destructive" : "default"}
            disabled={busy || preview?.identical || !targets.includes(targetHost) || !targetPath.startsWith("/")}>
            {busy ? "处理中…" : preview ? preview.overwrite ? "确认覆盖" : "确认同步" : "检查目标"}
          </Button>}
        </div>
      </form>
    </Dialog>
  );
}

import { useEffect, useRef, useState } from "react";
import { APIError, post } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { errorMessage } from "@/lib/errors";

interface RootTarget {
  id: string;
  host_id: string;
  address: string;
  root: string;
}

export function missingRootTarget(error: unknown, workspace: string, host: string, root: string): RootTarget | null {
  if (!(error instanceof APIError) || error.status !== 404 || error.errorCode !== "workspace_root_missing") return null;
  const data = error.data as Partial<RootTarget> | null;
  if (data?.id !== workspace || data.host_id !== host || data.root !== root || typeof data.address !== "string" || !data.address) return null;
  return { id: workspace, host_id: host, address: data.address, root };
}

export function MissingRootDialog({ target, refresh }: { target: RootTarget; refresh: () => void }) {
  const [open, setOpen] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const pending = useRef<AbortController | null>(null);
  useEffect(() => () => pending.current?.abort(), []);

  async function create() {
    if (pending.current) return;
    const controller = new AbortController();
    pending.current = controller;
    setSaving(true);
    setError("");
    try {
      await post("/api/fkteams/remote/admin/workspaces/" + encodeURIComponent(target.id) + "/root", target, {signal: controller.signal});
      if (!controller.signal.aborted) refresh();
    } catch (cause) {
      if (!controller.signal.aborted) {
        if (cause instanceof APIError && cause.status === 428) refresh();
        else setError(errorMessage(cause));
      }
    } finally {
      pending.current = null;
      if (!controller.signal.aborted) setSaving(false);
    }
  }

  return <div className="flex flex-wrap items-center gap-3 p-4">
    <p className="text-sm text-muted-foreground">工作空间根目录尚未创建。</p>
    <Button size="sm" variant="outline" onClick={() => setOpen(true)}>创建目录</Button>
    <Dialog title="创建工作空间目录？" open={open} onOpenChange={setOpen} closeDisabled={saving} className="max-w-lg"
      footer={<div className="flex justify-end gap-2">
        <Button variant="outline" disabled={saving} onClick={() => setOpen(false)}>取消</Button>
        <Button disabled={saving} onClick={() => void create()}>{saving ? "正在创建…" : "确认创建"}</Button>
      </div>}>
      <p className="mb-3 text-sm">服务器上没有这个目录。创建后即可浏览工作空间。</p>
      <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2 rounded-lg border bg-muted/40 p-3 text-sm">
        <dt className="text-muted-foreground">服务器</dt><dd className="break-all">{target.address}</dd>
        <dt className="text-muted-foreground">目录</dt><dd className="break-all font-mono">{target.root}</dd>
      </dl>
      {error && <p role="alert" className="mt-3 text-sm text-destructive">{error}</p>}
    </Dialog>
  </div>;
}

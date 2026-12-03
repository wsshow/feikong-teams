import { useEffect, useRef, useState } from "react";
import { APIError, request } from "@/api/client";
import { Button } from "@/components/ui/button";

interface Snapshot { content: string; version: string; can_edit: boolean }

export function RemoteTextEditor({ workspace, path }: { workspace: string; path: string }) {
  const [base, setBase] = useState<Snapshot>();
  const [latest, setLatest] = useState<Snapshot>();
  const [draft, setDraft] = useState("");
  const [message, setMessage] = useState("");
  const [busy, setBusy] = useState(false);
  const [conflict, setConflict] = useState(false);
  const active = useRef<AbortController | null>(null);
  useEffect(() => () => active.current?.abort(), []);
  const url = `/api/fkteams/remote/workspaces/${encodeURIComponent(workspace)}/text`;
  async function run(save: boolean) {
    if (active.current || !path) return;
    const controller = new AbortController();
    active.current = controller;
    setBusy(true);
    setMessage("");
    try {
      if (save && base) {
        const result = await request<{version: string}>(url, {
          signal: controller.signal, method: "PUT", body: JSON.stringify({ path, content: draft, expected_version: base.version }),
        });
        if (controller.signal.aborted) return;
        setBase({ ...base, content: draft, version: result.version });
        setMessage("已保存");
      } else {
        const fetched = await request<Snapshot>(url + "?" + new URLSearchParams({path}), {signal: controller.signal});
        if (controller.signal.aborted) return;
        if (conflict) setLatest(fetched);
        else { setBase(fetched); setDraft(fetched.content); }
      }
    } catch (error) {
      if (controller.signal.aborted) return;
      if (error instanceof APIError && error.status === 409) setConflict(true);
      setMessage(error instanceof Error ? error.message : String(error));
    } finally {
      active.current = null;
      if (!controller.signal.aborted) setBusy(false);
    }
  }
  return <section aria-label="远端文本编辑" className="mt-3 grid gap-2">
    {!base && <Button type="button" variant="outline" disabled={!path || busy} onClick={() => void run(false)}>打开文本</Button>}
    {base && <>
      <label className="grid gap-1 text-sm">{base.can_edit ? "编辑" : "查看"} {path}
        <textarea className="min-h-40 rounded-md border bg-background p-2 font-mono" value={draft} readOnly={!base.can_edit || busy} onChange={e => setDraft(e.target.value)} />
      </label>
      {base.can_edit && <Button type="button" disabled={busy || conflict || base.content === draft} onClick={() => void run(true)}>保存远端文本</Button>}
      {conflict && !latest && <Button type="button" variant="outline" disabled={busy} onClick={() => void run(false)}>对照服务器最新内容</Button>}
      {latest && <><pre aria-label="服务器最新内容" className="max-h-44 overflow-auto whitespace-pre-wrap">{latest.content}</pre>
        <Button type="button" variant="outline" onClick={() => { setBase(latest); setLatest(undefined); setConflict(false); setMessage(""); }}>保留草稿，以此版本继续编辑</Button></>}
    </>}
    {message && <p role="status">{message}</p>}
  </section>;
}

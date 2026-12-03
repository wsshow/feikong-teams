import { useEffect, useRef, useState } from "react";
import { jobRequest } from "./job-request";
import { APIError, request } from "@/api/client";
import { Button } from "@/components/ui/button";

import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";

interface Snapshot { content: string; version: string; can_edit: boolean; can_verify?: boolean }

export function RemoteTextEditor({ workspace, path, onJobSubmitted, onNeedsConnection }: { workspace: string; path: string; onJobSubmitted?: () => void; onNeedsConnection?: () => void }) {
  const [base, setBase] = useState<Snapshot>();
  const [latest, setLatest] = useState<Snapshot>();
  const [draft, setDraft] = useState("");
  const [message, setMessage] = useState("");
  const [busy, setBusy] = useState(false);
  const [conflict, setConflict] = useState(false);
  const active = useRef<AbortController | null>(null);
  useEffect(() => () => active.current?.abort(), []);
  const submission = useRef({ body: "", key: "" });
  const [timeout, setTimeoutSeconds] = useState(30);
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
      if (error instanceof APIError && error.status === 428) onNeedsConnection?.();
      if (save && (!(error instanceof APIError) || [409, 502, 504].includes(error.status))) setConflict(true);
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
        <Textarea className="min-h-40 font-mono" value={draft} readOnly={!base.can_edit || busy} onChange={e => setDraft(e.target.value)} />
      </label>
      {base.can_verify === false ? <p className="text-sm text-muted-foreground">后台版本核验需要在连接设置中配置 SSH 密钥。</p> : <div className="flex flex-wrap items-center gap-2">
        <label>核验超时（秒） <Input type="number" min="1" max="30" className="inline-flex w-16 [appearance:textfield] [&::-webkit-inner-spin-button]:appearance-none" value={timeout} onChange={e => { setTimeoutSeconds(Number(e.target.value)); }} /></label>
        <Button type="button" variant="outline" disabled={busy || timeout<1 || timeout>30} onClick={async()=>{
          if(active.current)return;
          const controller=new AbortController();active.current=controller;setBusy(true);
          const spec = {workspace, path, version:base.version, timeout};
          try {
            submission.current = jobRequest(submission.current, JSON.stringify(spec));
            await request("/api/fkteams/remote/jobs",{method:"POST",signal:controller.signal,body:JSON.stringify({key:submission.current.key,...spec})});
            if(!controller.signal.aborted){submission.current={body:"",key:""};onJobSubmitted?.();setMessage("已提交，可在工作空间作业中查看");}
          } catch(e){if(!controller.signal.aborted)setMessage(e instanceof Error?e.message:String(e));}
          finally{active.current=null;if(!controller.signal.aborted)setBusy(false);}
        }}>提交版本核验作业</Button>
      </div>}
      {base.can_edit && <Button type="button" disabled={busy || conflict || base.content === draft} onClick={() => void run(true)}>保存远端文本</Button>}
      {conflict && !latest && <Button type="button" variant="outline" disabled={busy} onClick={() => void run(false)}>对照服务器最新内容</Button>}
      {latest && <><pre aria-label="服务器最新内容" className="max-h-44 overflow-auto whitespace-pre-wrap">{latest.content}</pre>
        <Button type="button" variant="outline" onClick={() => { setBase(latest); setLatest(undefined); setConflict(false); setMessage(""); }}>保留草稿，以此版本继续编辑</Button></>}
    </>}
    {message && <p role="status">{message}</p>}
  </section>;
}

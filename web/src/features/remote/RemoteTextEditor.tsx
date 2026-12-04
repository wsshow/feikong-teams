import { useCallback, useEffect, useRef, useState } from "react";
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
  const [unsupported, setUnsupported] = useState("");
  const active = useRef<AbortController | null>(null);
  const submission = useRef({ body: "", key: "" });
  const [timeout, setTimeoutSeconds] = useState(30);
  const url = `/api/fkteams/remote/workspaces/${encodeURIComponent(workspace)}/text`;
  const loadText = useCallback(async (compare = false) => {
    if (active.current || !path) return;
    const controller = new AbortController();
    active.current = controller;
    setBusy(true);
    setMessage("");
    setUnsupported("");
    try {
      const fetched = await request<Snapshot>(url + "?" + new URLSearchParams({ path }), { signal: controller.signal });
      if (controller.signal.aborted) return;
      if (fetched.content.includes("\0")) {
        setUnsupported("此文件不支持文本预览。");
      } else if (compare) {
        setLatest(fetched);
      } else {
        setBase(fetched);
        setDraft(fetched.content);
      }
    } catch (error) {
      if (controller.signal.aborted) return;
      if (error instanceof APIError && error.status === 428) onNeedsConnection?.();
      if (error instanceof APIError && [413, 422].includes(error.status)) {
        setUnsupported(error.status === 413 ? "文件过大，不支持预览。" : "此文件不支持文本预览。");
      } else {
        setMessage(error instanceof Error ? error.message : String(error));
      }
    } finally {
      if (active.current === controller) active.current = null;
      if (!controller.signal.aborted) setBusy(false);
    }
  }, [url, path, onNeedsConnection]);

  useEffect(() => {
    void loadText();
    return () => {
      active.current?.abort();
      active.current = null;
    };
  }, [loadText]);

  async function save() {
    if (active.current || !base) return;
    const controller = new AbortController();
    active.current = controller;
    setBusy(true);
    setMessage("");
    try {
      const result = await request<{ version: string }>(url, {
        signal: controller.signal, method: "PUT", body: JSON.stringify({ path, content: draft, expected_version: base.version }),
      });
      if (controller.signal.aborted) return;
      setBase({ ...base, content: draft, version: result.version });
      setMessage("已保存");
    } catch (error) {
      if (controller.signal.aborted) return;
      if (error instanceof APIError && error.status === 428) onNeedsConnection?.();
      if (!(error instanceof APIError) || [409, 502, 504].includes(error.status)) setConflict(true);
      setMessage(error instanceof Error ? error.message : String(error));
    } finally {
      if (active.current === controller) active.current = null;
      if (!controller.signal.aborted) setBusy(false);
    }
  }
  return <section aria-label="远端文本编辑" className="mt-3 grid gap-2">
    {!base && busy && <p role="status" className="text-sm text-muted-foreground">正在读取文件…</p>}
    {unsupported && <p role="status" className="text-sm text-muted-foreground">{unsupported}</p>}
    {!base && message && <Button type="button" variant="outline" disabled={busy} onClick={() => void loadText()}>重试</Button>}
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
      {base.can_edit && <Button type="button" disabled={busy || conflict || base.content === draft} onClick={() => void save()}>保存远端文本</Button>}
      {conflict && !latest && <Button type="button" variant="outline" disabled={busy} onClick={() => void loadText(true)}>对照服务器最新内容</Button>}
      {latest && <><pre aria-label="服务器最新内容" className="max-h-44 overflow-auto whitespace-pre-wrap">{latest.content}</pre>
        <Button type="button" variant="outline" onClick={() => { setBase(latest); setLatest(undefined); setConflict(false); setMessage(""); }}>保留草稿，以此版本继续编辑</Button></>}
    </>}
    {message && <p role="status">{message}</p>}
  </section>;
}

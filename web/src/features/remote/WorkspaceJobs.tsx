import { useEffect, useState } from "react";
import { get, post } from "@/api/client";
import { Button } from "@/components/ui/button";
import { BatchJobs } from "./BatchJobs";

interface Job {
  id: string;
  workspace: string;
  path: string;
  state: string;
  updated: number;
  version: string;
  timeout: number;
  batch?: string;
}
interface Transition { sequence: number; at: number; state: string; snapshot?: boolean }
interface Completion {
  job: string;
  state: string;
  workspace: string;
  path: string;
}
const states: Record<string, string> = {
  queued: "排队中", running: "运行中", cancelling: "正在取消", succeeded: "版本一致", changed: "文件已变更",
  denied: "授权已失效", unconfirmed: "结果未确认", timed_out: "已超时", cancelled: "已取消", interrupted: "服务中断", skipped: "依赖未通过",
};

export function WorkspaceJobs() {
  const [open, setOpen] = useState(false);
  const [jobs, setJobs] = useState<Job[]>([]);
  const [events, setEvents] = useState<Completion[]>([]);
  const [detail, setDetail] = useState("");
  const [history, setHistory] = useState<Transition[]>([]);
  const [error, setError] = useState("");
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    if (!open) return;
    const controller = new AbortController();
    let timer: number;
    async function refresh() {
      try {
        const options = { signal: controller.signal };
        const [rows, inbox, records] = await Promise.all([
          get<Job[]>("/api/fkteams/remote/jobs", options),
          get<Completion[]>("/api/fkteams/remote/jobs/events", options),
          detail ? get<Transition[]>(`/api/fkteams/remote/jobs/${encodeURIComponent(detail)}/history`, options) : Promise.resolve([]),
        ]);
        if (!controller.signal.aborted) {
          setJobs(rows);
          setEvents(inbox);
          setHistory(records);
          setError("");
        }
      } catch (e) {
        if (!controller.signal.aborted) setError(e instanceof Error ? e.message : String(e));
      }
      if (!controller.signal.aborted) timer = window.setTimeout(refresh, 2500);
    }
    void refresh();
    return () => { controller.abort(); window.clearTimeout(timer); };
  }, [open, revision, detail]);

  async function change(path: string) {
    try {
      await post("/api/fkteams/remote/jobs/" + path, {});
      setRevision(v => v + 1);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  }

  return <section className="mt-4 space-y-2 border-t pt-3">
    <Button variant="outline" aria-expanded={open} onClick={() => setOpen(!open)}>工作空间作业</Button>
    {open && <>
      {events.length > 0 && <section aria-label="完成通知" className="rounded border p-3">
        <h3 className="mb-2 font-medium">完成通知</h3>
        {events.map(event => <div className="flex flex-wrap items-center gap-3 py-1 text-sm" key={event.job}>
          <span>{event.workspace} / {event.path} · {states[event.state]}</span>
          <Button variant="outline" onClick={() => void change(`events/${encodeURIComponent(event.job)}/ack`)}>确认收件</Button>
        </div>)}
      </section>}
      <BatchJobs templates={jobs} refresh={() => setRevision(v => v + 1)} />
      {jobs.length === 0 && !error && <p>当前没有作业。</p>}
      {jobs.map(j => <div className="flex flex-wrap items-center gap-3 border-b py-2 text-sm" key={j.id}>
        <span className="break-all">{j.workspace} / {j.path}</span>
        {j.batch && <span>批次 {j.batch.slice(0,8)}</span>}
        <span>{states[j.state] || j.state}</span>
        <Button variant="outline" aria-expanded={detail === j.id} onClick={() => { setHistory([]); setDetail(detail === j.id ? "" : j.id); }}>执行记录</Button>
        {detail === j.id && <ol aria-label="状态记录" className="w-full space-y-1">
          {history.map(h => <li key={h.sequence}>{new Date(h.at * 1000).toLocaleString()} · {states[h.state]}{h.snapshot ? "（迁移快照）" : ""}</li>)}
        </ol>}
        {["queued", "running"].includes(j.state) && <Button variant="outline" onClick={() => void change(`${encodeURIComponent(j.id)}/cancel`)}>取消作业</Button>}
      </div>)}
      {error && <p role="alert">{error}</p>}
    </>}
  </section>;
}

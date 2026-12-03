import { pollWhileVisible } from "@/lib/pollWhileVisible";
import { useEffect, useState } from "react";
import { APIError, get, post } from "@/api/client";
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

export function WorkspaceJobs({ refreshKey = 0 }: { refreshKey?: number }) {
  const [jobs, setJobs] = useState<Job[]>([]);
  const [events, setEvents] = useState<Completion[]>([]);
  const [detail, setDetail] = useState("");
  const [history, setHistory] = useState<Transition[]>([]);
  const [error, setError] = useState("");
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    let retryDelay = 2500;
    let trackingJobs = false;
    return pollWhileVisible(async (signal) => {
      try {
        const options = { signal };
        const rows = await get<Job[]>("/api/fkteams/remote/jobs", options);
        if (signal.aborted) return;
        // 先读作业，再读完成通知，保证最后一次刷新也能收到刚结束的作业。
        const [inbox, records] = await Promise.all([
          get<Completion[]>("/api/fkteams/remote/jobs/events", options),
          detail ? get<Transition[]>(`/api/fkteams/remote/jobs/${encodeURIComponent(detail)}/history`, options) : Promise.resolve([]),
        ]);
        if (signal.aborted) return;
        setJobs(rows);
        setEvents(inbox);
        setHistory(records);
        setError("");
        trackingJobs = rows.some(job => ["queued", "running", "cancelling"].includes(job.state));
        retryDelay = 2500;
        if (trackingJobs) return 2500;
      } catch (e) {
        if (signal.aborted) return;
        setError(e instanceof Error ? e.message : String(e));
        if (trackingJobs && (!(e instanceof APIError) || e.status >= 500)) {
          retryDelay = Math.min(30000, retryDelay * 2);
          return retryDelay;
        }
      }
    });
  }, [refreshKey, revision, detail]);

  async function change(path: string) {
    try {
      await post("/api/fkteams/remote/jobs/" + path, {});
      setRevision(v => v + 1);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  }

  return <section aria-label="工作空间作业" className="space-y-3">
      <h2 className="text-lg font-semibold">工作空间作业</h2>
      {events.length > 0 && <section aria-label="完成通知" className="rounded border p-3">
        <h3 className="mb-2 font-medium">完成通知</h3>
        {events.map(event => <div className="flex flex-wrap items-center gap-3 py-1 text-sm" key={event.job}>
          <span>{event.workspace} / {event.path} · {states[event.state]}</span>
          <Button variant="outline" onClick={() => void change(`events/${encodeURIComponent(event.job)}/ack`)}>确认收件</Button>
        </div>)}
      </section>}
      <BatchJobs templates={jobs} refresh={() => setRevision(v => v + 1)} />
      {jobs.length === 0 && !error && <p>暂无核验作业。打开工作空间内的文本文件后，可提交版本核验。</p>}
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
  </section>;
}

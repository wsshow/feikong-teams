import { useEffect, useState } from "react";
import { BatchJobs } from "./BatchJobs";
import { get, post } from "@/api/client";
import { Button } from "@/components/ui/button";

interface Job {id:string; workspace:string; path:string; state:string; updated:number;version:string;timeout:number;batch?:string}
const states:Record<string,string>={queued:"排队中",running:"运行中",cancelling:"正在取消",succeeded:"版本一致",changed:"文件已变更",denied:"授权已失效",unconfirmed:"结果未确认",timed_out:"已超时",cancelled:"已取消",interrupted:"服务中断",skipped:"依赖未通过"};
export function WorkspaceJobs() {
  const [open,setOpen]=useState(false);
  const [jobs,setJobs]=useState<Job[]>([]);
  const [error,setError]=useState("");
  const [revision,setRevision]=useState(0);
  useEffect(()=>{
    if(!open)return;
    const controller=new AbortController();
    let timer:number;
    async function refresh() {
      try {
        const rows=await get<Job[]>("/api/fkteams/remote/jobs",{signal:controller.signal});
        if(!controller.signal.aborted){setJobs(rows);setError("");}
      } catch(e){if(!controller.signal.aborted)setError(e instanceof Error?e.message:String(e));}
      if(!controller.signal.aborted)timer=window.setTimeout(refresh,2500);
    }
    void refresh();
    return ()=>{controller.abort();window.clearTimeout(timer);};
  },[open,revision]);
  return <section className="mt-4 space-y-2 border-t pt-3">
    <Button variant="outline" aria-expanded={open} onClick={()=>setOpen(!open)}>工作空间作业</Button>
    {open && <><BatchJobs templates={jobs} refresh={()=>setRevision(v=>v+1)}/>{jobs.length===0 && !error && <p>当前没有作业。</p>}
      {jobs.map(j=><div className="flex flex-wrap items-center gap-3 border-b py-2 text-sm" key={j.id}>
        <span className="break-all">{j.workspace} / {j.path}</span>{j.batch && <span>批次 {j.batch.slice(0,8)}</span>}<span>{states[j.state] || j.state}</span>
        {["queued","running"].includes(j.state) && <Button variant="outline" onClick={async()=>{
          try{await post(`/api/fkteams/remote/jobs/${encodeURIComponent(j.id)}/cancel`,{});setRevision(v=>v+1);}
          catch(e){setError(e instanceof Error?e.message:String(e));}
        }}>取消作业</Button>}
      </div>)}
      {error && <p role="alert">{error}</p>}</>}
  </section>;
}

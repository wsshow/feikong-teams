import { useState } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";

export interface ReviewResult {
  valid: boolean;
  over_limit: boolean;
  steps: { id: string; issues: string[] }[];
}

const issues: Record<string, string> = {
  repeated_node: "节点或登记地址重复",
  unknown_host: "主机已不存在",
  missing_host_trust: "缺少有效的主机密钥指纹",
  revoked_credential: "签名凭证已撤销",
  missing_identity: "缺少有效的签名身份",
};

interface ProbeStep { id: string; status: string; offered_host_key?: string; reused?: boolean }
export interface ProbeResult { prefix: ProbeStep[]; targets: ProbeStep[] }
export const probeStatusNames: Record<string, string> = {
  capacity: "跳板连接已满，请稍后重试", verified: "指纹和登录均已验证", identity_unavailable: "登录凭证不可用",
  unreachable: "无法到达该节点或转发被拒绝", authentication_failed: "SSH 握手或登录失败",
  host_trust_unavailable: "无法读取非空小队服务端的 known_hosts 文件",
  host_key_changed: "主机指纹不匹配", timeout: "验证超时", disconnected: "连接已断开",
  unconfirmed: "上游检查超时，当前状态待确认", invalidated: "上游断开，验证已失效", skipped: "未尝试",
};

export interface StoredRoute { id: string; revision: string; max_jumps: number; prefix: string[]; targets: string[] }

export function RouteReview({ hosts, review, probe, routes, save, remove }: {
  hosts: { id: string }[];
  routes: StoredRoute[];
  save: (r: StoredRoute) => Promise<boolean>;
  remove: (r: StoredRoute) => Promise<boolean>;
  probe: (prefix: string[], targets: string[], maxJumps: number, route?: StoredRoute) => Promise<ProbeResult | undefined>;
  review: (nodes: string[], maxJumps: number) => Promise<ReviewResult | undefined>;
}) {
  const [nodes, setNodes] = useState([""]);
  const [limit, setLimit] = useState("3");
  const [result, setResult] = useState<ReviewResult>();
  const [second, setSecond] = useState("");
  const [live, setLive] = useState<ProbeResult>();
  const [loaded,setLoaded]=useState<StoredRoute>();
  const [name,setName]=useState("");
  const [bindings,setBindings]=useState<string[]>([]);
  const prefix=nodes.slice(0,-1);
  const targets=second ? [nodes[nodes.length-1],second] : nodes.slice(-1);
  const bound=[...new Set([...targets,...bindings])].filter(Boolean);
  const unsaved=loaded && (loaded.max_jumps!==Number(limit) || loaded.prefix.join("/")!==prefix.join("/") || targets.some(id=>!loaded.targets.includes(id)));
  function loadRoute(r?:StoredRoute) {
    setLoaded(r);setName(r?.id || "");setBindings(r?.targets || []);
    setLimit(String(r?.max_jumps ?? 3));setSecond("");
    update(r ? [...r.prefix,r.targets[0]] : [""]);
  }
  function update(next: string[]) {
    setLive(undefined);
    if (next.includes(second)) setSecond("");
    setNodes(next);
    setResult(undefined);
  }
  return <form className="space-y-3" onSubmit={async e => {
    e.preventDefault();
    setResult(undefined);
    setLive(undefined);
    setResult(await review(nodes, Number(limit)));
  }}>
    <label className="grid max-w-lg gap-1 text-sm">已保存路线<select className="min-h-11 rounded-md border bg-background px-2" value={loaded?.id || ""} onChange={e => loadRoute(routes.find(r=>r.id===e.target.value))}>
      <option value="">临时路线或新建路线</option>
      {routes.map(r=><option key={r.id} value={r.id}>{r.id}</option>)}
    </select></label>
    <p className="text-sm text-muted-foreground">按连接顺序选择跳板和目标。配置检查读取目录；实连验证会校验每一跳的主机指纹并登录，目标连接在验证结束后关闭。</p>
    <label className="grid max-w-xs gap-1 text-sm">允许的中间跳板数
      <Input type="number" value={limit} min={0} max={32} required onChange={e => { setLive(undefined); setLimit(e.target.value); setResult(undefined); }}/>
    </label>
    {nodes.map((id, i) => <div key={i} className="flex flex-wrap items-end gap-2">
      <label className="grid min-w-40 flex-1 gap-1 text-sm">{i === nodes.length - 1 ? "目标主机" : `跳板 ${i + 1}`}
        <select required className="min-h-11 rounded-md border bg-background px-2" value={id} onChange={e => update(nodes.map((n,j) => j === i ? e.target.value : n))}>
          <option value="">选择主机</option>
          {hosts.map(h => <option key={h.id}>{h.id}</option>)}
        </select>
      </label>
      {nodes.length > 1 && <Button type="button" variant="outline" aria-label={`移除第 ${i+1} 个节点`} onClick={() => update(nodes.filter((_,j) => j !== i))}>移除</Button>}
    </div>)}
    <div className="flex flex-wrap gap-2">
      <Button type="button" variant="outline" disabled={nodes.length >= 33} onClick={() => update([...nodes.slice(0,-1), "", nodes[nodes.length-1]])}>在目标前添加跳板</Button>
      <Button type="submit" disabled={nodes.some(id => !id)}>检查路线配置</Button>
    </div>
    <label className="grid max-w-lg gap-1 text-sm">实连验证的第二个目标（可选，共用上方跳板）
      <select className="min-h-11 rounded-md border bg-background px-2" value={second} onChange={e => {setSecond(e.target.value); setLive(undefined);}}>
        <option value="">只验证一个目标</option>
        {hosts.filter(h => !nodes.includes(h.id)).map(h => <option key={h.id}>{h.id}</option>)}
      </select>
    </label>
    <details className="space-y-2 rounded-md border p-3"><summary className="cursor-pointer">保存路线与目标绑定</summary>
      <label className="grid gap-1 text-sm">路线 ID<Input value={name} disabled={!!loaded} onInput={e=>setName(e.currentTarget.value)} /></label>
      <label className="grid gap-1 text-sm">其他可选目标<select multiple className="min-h-16 rounded-md border bg-background px-2" value={bindings.filter(id=>!targets.includes(id))} onChange={e=>setBindings([...e.target.selectedOptions].map(o=>o.value))}>
        {hosts.filter(h=>!nodes.includes(h.id) && h.id!==second).map(h=><option key={h.id}>{h.id}</option>)}
      </select></label>
      <div className="flex flex-wrap gap-2">
        <Button type="button" variant="outline" disabled={!name || nodes.some(id=>!id) || !bound.length} onClick={async()=>{
          if(await save({id:name,revision:loaded?.revision || "",max_jumps:Number(limit),prefix,targets:bound.filter(id=>!prefix.includes(id))})) loadRoute();
        }}>保存路线</Button>
        {loaded && <Button type="button" variant="outline" onClick={async()=>{if(window.confirm(`删除路线 ${loaded.id} 及其目标绑定？`) && await remove(loaded)) loadRoute();}}>删除路线</Button>}
      </div>
    </details>
    {unsaved && <p role="status" className="text-sm">请先保存已修改的路线，再载入新版本实连。</p>}
    <Button type="button" disabled={!!unsaved || nodes.some(id => !id) || new Set(nodes).size !== nodes.length || nodes.includes(second) || limit === "" || nodes.length-1 > Number(limit)}
      onClick={async () => {
        setLive(undefined);
        setResult(undefined);
        setLive(await probe(prefix, targets, Number(limit), loaded));
      }}>实连验证</Button>
    {live && <div role="status"><h3 className="font-medium">本次实连结果</h3>
      <ul className="text-sm">{[...live.prefix,...live.targets].map((step,i) => <li key={step.id}>
        {i < live.prefix.length ? "跳板" : "目标"} {step.id} · {probeStatusNames[step.status] || step.status}{step.reused && "（复用已认证跳板）"}
      </li>)}</ul>
    </div>}
    {result && <div role="status" className="space-y-2">
      <p>{result.valid ? "目录配置检查通过，连通性尚未验证。" : "配置检查未通过。"}</p>
      {result.over_limit && <p>中间跳板数超过本次上限。</p>}
      <ol className="list-inside list-decimal text-sm">{result.steps.map((s,i) => <li key={i}>{s.id} · {s.issues.length ? s.issues.map(key => issues[key] || key).join("，") : "配置齐全"}</li>)}</ol>
    </div>}
  </form>;
}

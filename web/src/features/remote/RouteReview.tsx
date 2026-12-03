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

interface ProbeStep { id: string; status: string; reused?: boolean }
export interface ProbeResult { prefix: ProbeStep[]; targets: ProbeStep[] }
const statusNames: Record<string, string> = {
  capacity: "跳板连接已满，请稍后重试", verified: "指纹和登录均已验证", identity_unavailable: "登录凭证不可用",
  unreachable: "无法到达该节点或转发被拒绝", authentication_failed: "SSH 握手或登录失败",
  host_key_changed: "主机指纹不匹配", timeout: "验证超时", disconnected: "连接已断开",
  unconfirmed: "上游检查超时，当前状态待确认", invalidated: "上游断开，验证已失效", skipped: "未尝试",
};

export function RouteReview({ hosts, review, probe }: {
  hosts: { id: string }[];
  probe: (prefix: string[], targets: string[], maxJumps: number) => Promise<ProbeResult | undefined>;
  review: (nodes: string[], maxJumps: number) => Promise<ReviewResult | undefined>;
}) {
  const [nodes, setNodes] = useState([""]);
  const [limit, setLimit] = useState("3");
  const [result, setResult] = useState<ReviewResult>();
  const [second, setSecond] = useState("");
  const [live, setLive] = useState<ProbeResult>();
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
    <Button type="button" disabled={nodes.some(id => !id) || new Set(nodes).size !== nodes.length || nodes.includes(second) || limit === "" || nodes.length-1 > Number(limit)}
      onClick={async () => {
        setLive(undefined);
        setResult(undefined);
        setLive(await probe(nodes.slice(0,-1), second ? [nodes[nodes.length-1],second] : nodes.slice(-1), Number(limit)));
      }}>实连验证</Button>
    {live && <div role="status"><h3 className="font-medium">本次实连结果</h3>
      <ul className="text-sm">{[...live.prefix,...live.targets].map((step,i) => <li key={step.id}>
        {i < live.prefix.length ? "跳板" : "目标"} {step.id} · {statusNames[step.status] || step.status}{step.reused && "（复用已认证跳板）"}
      </li>)}</ul>
    </div>}
    {result && <div role="status" className="space-y-2">
      <p>{result.valid ? "目录配置检查通过，连通性尚未验证。" : "配置检查未通过。"}</p>
      {result.over_limit && <p>中间跳板数超过本次上限。</p>}
      <ol className="list-inside list-decimal text-sm">{result.steps.map((s,i) => <li key={i}>{s.id} · {s.issues.length ? s.issues.map(key => issues[key] || key).join("，") : "配置齐全"}</li>)}</ol>
    </div>}
  </form>;
}

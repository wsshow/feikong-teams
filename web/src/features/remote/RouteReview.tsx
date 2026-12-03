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

export function RouteReview({ hosts, review }: {
  hosts: { id: string }[];
  review: (nodes: string[], maxJumps: number) => Promise<ReviewResult | undefined>;
}) {
  const [nodes, setNodes] = useState([""]);
  const [limit, setLimit] = useState("3");
  const [result, setResult] = useState<ReviewResult>();
  function update(next: string[]) {
    setNodes(next);
    setResult(undefined);
  }
  return <form className="space-y-3" onSubmit={async e => {
    e.preventDefault();
    setResult(undefined);
    setResult(await review(nodes, Number(limit)));
  }}>
    <p className="text-sm text-muted-foreground">按连接顺序选择主机，最后一项为目标。此检查读取目录配置，不会连接目标或更改现有读取路径。</p>
    <label className="grid max-w-xs gap-1 text-sm">允许的中间跳板数
      <Input type="number" value={limit} min={0} max={32} required onChange={e => { setLimit(e.target.value); setResult(undefined); }}/>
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
    {result && <div role="status" className="space-y-2">
      <p>{result.valid ? "目录配置检查通过，连通性尚未验证。" : "配置检查未通过。"}</p>
      {result.over_limit && <p>中间跳板数超过本次上限。</p>}
      <ol className="list-inside list-decimal text-sm">{result.steps.map((s,i) => <li key={i}>{s.id} · {s.issues.length ? s.issues.map(key => issues[key] || key).join("，") : "配置齐全"}</li>)}</ol>
    </div>}
  </form>;
}

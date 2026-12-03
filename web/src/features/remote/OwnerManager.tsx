import { useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import { APIError, request } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { RouteReview, type ReviewResult, type ProbeResult, type StoredRoute } from "./RouteReview";
import { errorMessage } from "@/lib/errors";

import { ProbeVault, VaultKey, encodeBytes, type VaultProfile } from "./ProbeVault";

interface Subject { kind: string; id: string }
interface Credential { id: string; fingerprint: string; version: number; revoked: boolean }
interface Profile { credential_id?: string; username: string; host_key: string; identity: string }
interface Inventory {
  job_policy?: {parallel:number;quota:number;revision:number};
  routes?: StoredRoute[];
  credentials: Credential[];
  vault_profiles?: VaultProfile[];
  hosts: { id: string; address: string; profile?: Profile }[];
  editors?: {workspace: string; user: string}[];
  workspaces: { workspace: { id: string; host_id: string; root: string }; readers: Subject[] }[];
  managers: string[];
  keys: { id: string; subject: Subject; expires: number }[];
}
interface Entry { sequence: number; at: string; action: string; resource: string; actors: Subject[]; subject?: Subject; outcome: string }
const sections = ["主机", "SSH 凭证", "加密托管", "路线检查", "工作空间", "作业限制", "授权管理员", "只读凭据", "审计"] as const;
const subjectNames: Record<string, string> = { user: "用户", client: "客户端", agent: "智能体", system: "系统" };
function who(p: Subject) { return `${subjectNames[p.kind] || p.kind} · ${p.id}`; }
function field(form: FormData, key: string) { return String(form.get(key) || ""); }

function Text({ name, label, value = "", placeholder }: { name: string; label: string; value?: string; placeholder?: string }) {
  return <label className="grid min-w-0 gap-1 text-sm">{label}<Input name={name} required defaultValue={value} placeholder={placeholder} /></label>;
}
function Kind({ agent = false }: { agent?: boolean }) {
  return <label className="grid gap-1 text-sm">主体类型<select name="kind" className="min-h-10 rounded-md border bg-background px-2">
    {(agent ? ["user", "agent", "client"] : ["user", "client"]).map(k => <option key={k} value={k}>{subjectNames[k]}</option>)}
  </select></label>;
}
function Edit({ title, submit, children }: { title: string; submit: (data: FormData) => Promise<boolean>; children: ReactNode }) {
  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = event.currentTarget;
    if (await submit(new FormData(form))) form.reset();
  }
  return <form className="grid gap-3 rounded-lg border p-3 sm:grid-cols-2" onSubmit={save}>
    {children}<Button className="min-h-11 self-end sm:justify-self-start" type="submit">{title}</Button>
  </form>;
}

interface SignerStatus { loaded: boolean; algorithm?: string; version: number }
function CheckSigner({ check }: { check: () => Promise<SignerStatus | undefined> }) {
  const [status,setStatus]=useState<SignerStatus>();
  return <div className="flex flex-wrap items-center gap-2">
    <Button type="button" variant="outline" onClick={async () => { setStatus(undefined); setStatus(await check()); }}>检查 Agent 加载状态</Button>
    {status && <span role="status" className="text-sm">{status.loaded ? `已加载 · ${status.algorithm}` : "当前 Agent 中未找到该公钥"}</span>}
  </div>;
}

function ProfileIdentity({ profile, credentials }: { profile?: Profile; credentials: Credential[] }) {
  const [selected, setSelected] = useState(profile?.credential_id || "");
  return <>
    <label className="grid gap-1 text-sm">签名身份
      <select className="min-h-10 rounded-md border bg-background px-2" name="credential_id" value={selected} onChange={e => setSelected(e.target.value)}>
        <option value="">直接填写公钥指纹</option>
        {credentials.filter(c => !c.revoked || c.id === profile?.credential_id).map(c =>
          <option key={c.id} value={c.id} disabled={c.revoked}>{c.id} · v{c.version}{c.revoked && "（已撤销）"}</option>)}
      </select>
    </label>
    {!selected && <Text name="identity" label="SSH Agent 公钥指纹" placeholder="SHA256:…" value={profile?.identity}/>}
  </>;
}

export function OwnerManager({ onChanged }: { onChanged: () => void }) {
  const [vaultKey,setVaultKey]=useState<Uint8Array>();
  useEffect(()=>()=>{vaultKey?.fill(0);},[vaultKey]);
  const [owner, setOwner] = useState("");
  const [inventory, setInventory] = useState<Inventory>();
  const [section, setSection] = useState<typeof sections[number]>("主机");
  const [probeSession,setProbeSession]=useState("");
  useEffect(() => () => {
    if (!owner || !probeSession) return;
    void request("/api/fkteams/remote/admin/probe-session/close", {
      method:"POST", keepalive:true, authFailure:"ignore",
      headers:{"X-Fkteams-Remote-Owner":owner,"X-Fkteams-Probe-Session":probeSession},
    }).catch(() => {});
  },[owner,probeSession]);
  const [issued, setIssued] = useState("");
  const [entries, setEntries] = useState<Entry[]>();
  const [more, setMore] = useState(false);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState("");
  const [error, setError] = useState("");
  const running = useRef<AbortController | null>(null);
  useEffect(() => () => running.current?.abort(), []);

  function lock() {
    running.current?.abort();
    running.current = null;
    setProbeSession("");
    setVaultKey(undefined);
    setOwner(""); setInventory(undefined); setIssued(""); setEntries(undefined);
    setBusy(false); setError(""); setMessage("");
  }
  function call<T>(token: string, signal: AbortSignal, path: string, method = "GET", body?: unknown) {
    return request<T>(`/api/fkteams/remote/admin/${path}`, { method, signal, cache: "no-store",
      headers: { "X-Fkteams-Remote-Owner": token, ...(path==="route-probe" && probeSession ? {"X-Fkteams-Probe-Session":probeSession} : {}) }, body: body === undefined ? undefined : JSON.stringify(body) });
  }
  async function run(action: (signal: AbortSignal) => Promise<void>) {
    if (running.current) return false;
    const controller = new AbortController();
    running.current = controller;
    setBusy(true); setError(""); setMessage("");
    try {
      await action(controller.signal);
      return !controller.signal.aborted;
    } catch (cause) {
      if (!controller.signal.aborted) {
        if (cause instanceof APIError && [401, 403].includes(cause.status)) lock();
        setError(errorMessage(cause));
      }
      return false;
    } finally {
      if (running.current === controller) { running.current = null; setBusy(false); }
    }
  }
  function unlock(file: File) {
    return run(async signal => {
      if (file.size > 256) throw new Error("请选择应用数据目录中的 remote-owner.key");
      const token = (await file.text()).trim();
      const data = await call<Inventory>(token, signal, "catalog");
      if (!signal.aborted) { setOwner(token); setInventory(data); }
    });
  }
  function mutate(path: string, method: string, body?: unknown, prepare?: (signal: AbortSignal) => Promise<unknown>) {
    return run(async signal => {
      const payload = prepare ? await prepare(signal) : body;
      signal.throwIfAborted();
      const result = await call<{token: string} | null>(owner, signal, path, method, payload);
      if (signal.aborted) return;
      if (result?.token) setIssued(result.token);
      setMessage("已保存");
      onChanged();
      const data = await call<Inventory>(owner, signal, "catalog");
      if (!signal.aborted) setInventory(data);
    });
  }
  function refresh() {
    return run(async signal => {
      const data = await call<Inventory>(owner, signal, "catalog");
      if (!signal.aborted) setInventory(data);
    });
  }
  function audit(before = 0) {
    return run(async signal => {
      const page = await call<Entry[]>(owner, signal, `audit?before=${before}`);
      if (!signal.aborted) { setEntries(old => before ? [...(old || []), ...page] : page); setMore(page.length === 100); }
    });
  }
  function remove(label: string, description: string, action: () => unknown) {
    return <Button type="button" variant="outline" className="min-h-11" onClick={() => { if (window.confirm(description)) action(); }}>{label}</Button>;
  }
  return <section className="mt-6 space-y-3 border-t pt-4" aria-label="实例管理">
    <div className="flex flex-wrap items-center justify-between gap-2"><h2 className="font-semibold">实例管理</h2>
      {inventory && <Button variant="outline" onClick={lock}>锁定管理</Button>}
    </div>
    {!inventory ? <label className="grid max-w-lg gap-2 text-sm">选择实例管理凭据
      <span className="text-muted-foreground">文件位于服务端应用目录的 data/remote-owner.key，服务每次启动时更新。</span>
      <Input type="file" disabled={busy} onChange={e => { const file = e.target.files?.[0]; e.target.value = ""; if (file) void unlock(file); }} />
    </label> : <fieldset disabled={busy} className="min-w-0 space-y-4" aria-busy={busy}>
      <div className="flex flex-wrap gap-2">{sections.map(s => <Button key={s} type="button" variant={s === section ? "default" : "outline"} aria-pressed={s === section} onClick={() => { setSection(s); if (s === "审计") void audit(); }}>{s}</Button>)}
        {section !== "审计" && <Button type="button" variant="ghost" onClick={() => void refresh()}>刷新目录</Button>}
      </div>
      {section === "主机" && <>
        <Edit title="添加主机" submit={f => mutate("hosts", "POST", { id: field(f,"id"), address: field(f,"address") })}>
          <Text name="id" label="主机 ID"/><Text name="address" label="主机地址与端口" placeholder="server.example.org:22"/>
        </Edit>
        {inventory.hosts.map(h => <details key={h.id} className="rounded-lg border p-3"><summary className="cursor-pointer break-all">{h.id} · {h.address} · {h.profile ? "已绑定身份" : "待绑定身份"}</summary>
          <div className="mt-3 space-y-2"><Edit key={JSON.stringify(h.profile)} title="保存读取身份" submit={f => mutate(`hosts/${encodeURIComponent(h.id)}/profile`, "PUT", Object.fromEntries(f))}>
            <Text name="username" label="远端只读用户名" value={h.profile?.username}/>
            <Text name="host_key" label="已核对的主机指纹" placeholder="SHA256:…" value={h.profile?.host_key}/>
            <ProfileIdentity profile={h.profile} credentials={inventory.credentials || []} />
          </Edit>
          {remove("删除主机", `删除主机 ${h.id}？`, () => mutate(`hosts/${encodeURIComponent(h.id)}`,"DELETE"))}</div>
        </details>)}
      </>}
      {section === "加密托管" && <>
        <VaultKey unlocked={!!vaultKey} select={setVaultKey}/>
        <ProbeVault hosts={inventory.hosts} profiles={inventory.vault_profiles || []} vaultKey={vaultKey} mutate={mutate}/>
      </>}
      {section === "路线检查" && !!inventory.vault_profiles?.length && <VaultKey unlocked={!!vaultKey} select={setVaultKey}/>}
      {section === "路线检查" && <label className="flex min-h-11 items-center gap-2 text-sm">
        <input type="checkbox" checked={!!probeSession} onChange={e => setProbeSession(e.target.checked ? Array.from(crypto.getRandomValues(new Uint8Array(16)), b=>b.toString(16).padStart(2,"0")).join("") : "")}/>
        复用本次管理会话的跳板连接（空闲 30 秒后释放）
      </label>}
      {section === "路线检查" && <RouteReview hosts={inventory.hosts} routes={inventory.routes || []}
        save={r=>mutate(`routes/${encodeURIComponent(r.id)}`,"PUT",r)}
        remove={r=>mutate(`routes/${encodeURIComponent(r.id)}/remove`,"POST",{revision:r.revision})}
        probe={async (prefix,targets,maxJumps,route) => {
        let result: ProbeResult | undefined;
        const ok = await run(async signal => {
          const needsKey = inventory.vault_profiles?.some(p => [...prefix,...targets].includes(p.host_id));
          if(needsKey && (!vaultKey || !window.isSecureContext)) throw new Error("请通过 HTTPS 或本机回环地址打开页面并选择解锁文件");
          const path = route ? {route:route.id,revision:route.revision,targets} : {prefix,targets,max_jumps:maxJumps};
          result = await call<ProbeResult>(owner,signal,"route-probe","POST",{...path,vault_key:needsKey && vaultKey ? encodeBytes(vaultKey) : undefined});
        });
        return ok ? result : undefined;
      }} review={async (nodes,maxJumps) => {
        let result: ReviewResult | undefined;
        const ok = await run(async signal => {
          result = await call<ReviewResult>(owner,signal,"route-review","POST",{nodes,max_jumps:maxJumps});
        });
        return ok ? result : undefined;
      }} />}
      {section === "SSH 凭证" && <>
        <Edit title="登记 SSH 凭证" submit={f => mutate("credentials","POST",Object.fromEntries(f))}>
          <Text name="id" label="凭证 ID"/>
          <Text name="fingerprint" label="SSH Agent 公钥指纹" placeholder="SHA256:…"/>
        </Edit>
        {(inventory.credentials || []).map(c => {
          const endpoint = `credentials/${encodeURIComponent(c.id)}`;
          const bound = inventory.hosts.filter(h => h.profile?.credential_id === c.id).map(h => h.id);
          return <details key={c.id} className="space-y-2 rounded-lg border p-3">
            <summary className="cursor-pointer break-all">{c.id} · v{c.version} · {c.revoked ? "已撤销" : "可用"}</summary>
            <p className="break-all font-mono text-sm">{c.fingerprint}</p>
            <p className="break-all text-sm">绑定主机：{bound.join("、") || "无"}</p>
            {!c.revoked && <>
              <CheckSigner key={c.version} check={async () => {
                let result: SignerStatus | undefined;
                const ok = await run(async signal => {
                  result = await call<SignerStatus>(owner,signal,`${endpoint}/status`);
                  if (result.version !== c.version) throw new Error("凭证版本已变更，请刷新目录。");
                });
                return ok ? result : undefined;
              }}/>
              <Edit title="轮换公钥" submit={f => window.confirm(`轮换 ${c.id} 并中断使用旧身份的读取？`) ? mutate(endpoint, "PUT", {fingerprint:field(f,"fingerprint"),version:c.version}) : Promise.resolve(false)}>
                <Text name="fingerprint" label="新公钥指纹" placeholder="SHA256:…"/>
              </Edit>
              {remove("撤销 SSH 凭证", `永久撤销 ${c.id} 并中断绑定主机的读取？`, () => mutate(`${endpoint}/revoke`, "POST", {version:c.version}))}
            </>}
          </details>;
        })}
      </>}
      {section === "工作空间" && <>
        {inventory.hosts.length === 0 ? <p>请先添加主机。</p> : <Edit title="添加工作空间" submit={f => mutate("workspaces","POST",Object.fromEntries(f))}>
          <Text name="id" label="工作空间 ID"/><label className="grid gap-1 text-sm">所属主机<select name="host_id" className="rounded-md border bg-background px-2">{inventory.hosts.map(h => <option key={h.id}>{h.id}</option>)}</select></label>
          <Text name="root" label="远端根目录" placeholder="/srv/docs"/>
        </Edit>}
        {inventory.workspaces.map(({workspace:w, readers}) => <details key={w.id} className="rounded-lg border p-3">
          <summary className="cursor-pointer break-all">{w.id} · {w.host_id} · {w.root}</summary>
          <div className="mt-3 space-y-2"><Edit title="授予读取权限" submit={f => mutate(`workspaces/${encodeURIComponent(w.id)}/grants`,"PUT",{subject:Object.fromEntries(f),allow:true})}>
            <Kind agent/><Text name="id" label="主体 ID"/>
          </Edit>{readers.map(p => <div key={JSON.stringify(p)} className="flex flex-wrap items-center justify-between gap-2">{who(p)}
            {remove("撤销读取权限",`撤销 ${who(p)} 对 ${w.id} 的读取权限？`,() => mutate(`workspaces/${encodeURIComponent(w.id)}/grants`,"PUT",{subject:p,allow:false}))}</div>)}
          {readers.filter(p => p.kind === "user").map(p => {
            const enabled = inventory.editors?.some(g => g.workspace === w.id && g.user === p.id) ?? false;
            return <button key={p.id} className="block min-h-11 underline" onClick={() => void mutate(`workspaces/${encodeURIComponent(w.id)}/edit-grants`,"PUT",{user:p.id,allow:!enabled})}>{enabled ? "撤销" : "授予"} {p.id} 的文本编辑权限</button>;
          })}
          {remove("删除工作空间",`删除工作空间 ${w.id} 及其全部读取授权？`,() => mutate(`workspaces/${encodeURIComponent(w.id)}`,"DELETE"))}</div>
        </details>)}
      </>}
      {section === "作业限制" && inventory.job_policy && <Edit key={inventory.job_policy.revision} title="保存作业限制" submit={f =>
        mutate("job-policy","PUT",{parallel:Number(f.get("parallel")),quota:Number(f.get("quota")),revision:inventory.job_policy!.revision})}>
        <label className="grid gap-1 text-sm">实例并行作业数<Input type="number" name="parallel" min={1} max={8} defaultValue={inventory.job_policy.parallel} required/></label>
        <label className="grid gap-1 text-sm">每用户待处理作业上限<Input type="number" name="quota" min={1} max={512} defaultValue={inventory.job_policy.quota} required/></label>
      </Edit>}
      {section === "授权管理员" && <>
        <Edit title="添加授权管理员" submit={f => mutate("managers","POST",Object.fromEntries(f))}><Text name="username" label="Web 用户名"/></Edit>
        {inventory.managers.map(username => <div key={username} className="flex flex-wrap items-center justify-between gap-2">{username}
          {remove("移除管理员",`撤销 ${username} 管理读取授权的权限？`,() => mutate("managers/revoke","POST",{username}))}</div>)}
      </>}
      {section === "只读凭据" && <>
        <Edit title="签发只读凭据" submit={f => mutate("keys","POST",{id:field(f,"id"),ttl:field(f,"ttl"),subject:{kind:field(f,"kind"),id:field(f,"subject")}})}>
          <Text name="id" label="凭据 ID"/><Kind/><Text name="subject" label="主体 ID"/><Text name="ttl" label="有效期" value="24h"/>
        </Edit>
        {issued && <div role="status" className="space-y-2"><label className="block text-sm">新凭据（仅显示一次，请复制）<Input readOnly value={issued} onFocus={e => e.target.select()} /></label><Button variant="outline" onClick={() => setIssued("")}>已保存，隐藏凭据</Button></div>}
        {inventory.keys.map(k => <div key={k.id} className="flex flex-wrap items-center justify-between gap-2"><span>{k.id} · {who(k.subject)} · {new Date(k.expires*1000).toLocaleString()} 到期</span>
          {remove("注销凭据",`注销只读凭据 ${k.id}？`,() => mutate(`keys/${encodeURIComponent(k.id)}`,"DELETE"))}</div>)}
      </>}
      {section === "审计" && <div className="space-y-2">
        {entries?.length === 0 && <p>暂无审计记录。</p>}
        <ol className="divide-y">{entries?.map(e => <li key={e.sequence} className="break-all py-2 text-sm">#{e.sequence} · {new Date(e.at).toLocaleString()} · {e.actors.map(who).join(" / ")} · {e.action} · {e.resource}{e.subject && ` · ${who(e.subject)}`} · {e.outcome}</li>)}</ol>
        {more && <Button variant="outline" onClick={() => void audit(entries?.at(-1)?.sequence)}>更早的记录</Button>}
      </div>}
    </fieldset>}
    {message && <p role="status">{message}</p>}
    {error && <p role="alert">{error}</p>}
  </section>;
}

import { useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import { APIError, request } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { CheckOption, Choice, Disclosure, useConfirmAction } from "./RemoteControls";
import { SettingsNav, sectionHint } from "./SettingsNav";
import { RefreshCcw } from "lucide-react";
import { Dialog } from "@/components/ui/dialog";
import {HostFingerprint} from "./HostFingerprint";
import { HostPasswordLogin } from "./HostPasswordLogin";
import { EditConnection, HostConnections, NewConnection, type HostAction } from "./HostConnections";
import { RouteReview, probeStatusNames, type ReviewResult, type ProbeResult, type StoredRoute } from "./RouteReview";
import { errorMessage } from "@/lib/errors";

import { ProbeVault, VaultKey, encodeBytes, type VaultProfile } from "./ProbeVault";

import { WorkspaceSetup } from "./WorkspaceSetup";

interface Subject { kind: string; id: string }
interface Credential { id: string; fingerprint: string; version: number; revoked: boolean }
interface Profile { credential_id?: string; username: string; host_key: string; identity: string }
interface Inventory {
  current_user: string;
  connected_hosts?: string[];
  job_policy?: {parallel:number;quota:number;revision:number};
  routes?: StoredRoute[];
  credentials: Credential[];
  vault_profiles?: VaultProfile[];
  hosts: { id: string; address: string; saved_user?:string; profile?: Profile }[];
  editors?: {workspace: string; user: string}[];
  workspaces: { workspace: { id: string; host_id: string; root: string }; readers: Subject[] }[];
  keys: { id: string; subject: Subject; expires: number }[];
}
interface Entry { sequence: number; at: string; action: string; resource: string; actors: Subject[]; subject?: Subject; outcome: string }
const subjectNames: Record<string, string> = { user: "用户", client: "客户端", agent: "智能体", system: "系统" };
function who(p: Subject) { return `${subjectNames[p.kind] || p.kind} · ${p.id}`; }
function field(form: FormData, key: string) { return String(form.get(key) || ""); }

function Text({ name, label, value = "", placeholder }: { name: string; label: string; value?: string; placeholder?: string }) {
  return <label className="grid min-w-0 gap-1 text-sm">{label}<Input name={name} required defaultValue={value} placeholder={placeholder} /></label>;
}
function Kind({ agent = false }: { agent?: boolean }) {
  return <Choice label="主体类型" name="kind" options={agent ? ["user", "agent", "client"] : ["user", "client"]} labels={subjectNames}/>;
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
    <Choice label="签名身份" name="credential_id" value={selected} onChange={setSelected}
      options={["", ...credentials.filter(c => !c.revoked).map(c => c.id)]}
      labels={{"": "直接填写公钥指纹", ...Object.fromEntries(credentials.map(c => [c.id, c.id + " · v" + c.version + (c.revoked ? "（已撤销）" : "")]))}}/>
    {!selected && <Text name="identity" label="SSH Agent 公钥指纹" placeholder="SHA256:…" value={profile?.identity}/>}
  </>;
}

export function OwnerManager({ onChanged, onOpen, onOpenHost, initialHost = "", externalSection, onDismiss }: {
  onChanged: () => void; onOpen: (id: string) => void; onOpenHost:(id:string)=>void; initialHost?: string;
  externalSection?: string; onDismiss?: () => void;
}) {
  const {confirm, dialog} = useConfirmAction();
  const [vaultKey,setVaultKey]=useState<Uint8Array>();
  useEffect(()=>()=>{vaultKey?.fill(0);},[vaultKey]);
  const [inventory, setInventory] = useState<Inventory>();
  const [section, setSection] = useState(externalSection || "");
  const [showNav, setShowNav] = useState(false);
  const [chosenHost, setChosenHost] = useState(initialHost);
  const [probeSession,setProbeSession]=useState("");
  useEffect(() => () => {
    if (!probeSession) return;
    void request("/api/fkteams/remote/admin/probe-session/close", {
      method:"POST", keepalive:true, authFailure:"ignore",
      headers:{"X-Fkteams-Probe-Session":probeSession},
    }).catch(() => {});
  },[probeSession]);
  const [issued, setIssued] = useState("");
  const [entries, setEntries] = useState<Entry[]>();
  const [more, setMore] = useState(false);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState("");
  const [error, setError] = useState("");
  const running = useRef<AbortController | null>(null);
  useEffect(() => {
    void refresh();
    return () => {
      running.current?.abort();
      running.current = null;
    };
  }, []);

  function call<T>(signal: AbortSignal, path: string, method = "GET", body?: unknown) {
    return request<T>(`/api/fkteams/remote/admin/${path}`, {
      method, signal, cache: "no-store",
      headers: path === "route-probe" && probeSession ? { "X-Fkteams-Probe-Session": probeSession } : undefined,
      body: body === undefined ? undefined : JSON.stringify(body),
    });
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
        if (cause instanceof APIError && [401, 403].includes(cause.status)) {
          setInventory(undefined); setVaultKey(undefined); setProbeSession(""); setIssued(""); setEntries(undefined);
        }
        setError(errorMessage(cause));
      }
      return false;
    } finally {
      if (running.current === controller) { running.current = null; setBusy(false); }
    }
  }
  function mutate(path: string, method: string, body?: unknown, prepare?: (signal: AbortSignal) => Promise<unknown>) {
    return run(async signal => {
      const payload = prepare ? await prepare(signal) : body;
      signal.throwIfAborted();
      const result = await call<{token: string} | null>(signal, path, method, payload);
      if (signal.aborted) return;
      if (result?.token) setIssued(result.token);
      setMessage("已保存");
      onChanged();
      const data = await call<Inventory>(signal, "catalog");
      if (!signal.aborted) setInventory(data);
    });
  }
  function addHost(id: string, address: string) {
    return run(async signal => {
      const host = {id, address};
      await call(signal, "hosts", "POST", host);
      if (signal.aborted) return;
      setInventory(old => old && {...old, hosts: [...old.hosts, host]});
      setMessage("连接已保存");
      onChanged();
    });
  }
  function refresh() {
    return run(async signal => {
      const data = await call<Inventory>(signal, "catalog");
      if (!signal.aborted) {
        setInventory(data);
      }
    });
  }
  function audit(before = 0) {
    return run(async signal => {
      const page = await call<Entry[]>(signal, `audit?before=${before}`);
      if (!signal.aborted) { setEntries(old => before ? [...(old || []), ...page] : page); setMore(page.length === 100); }
    });
  }
  function remove(label: string, description: string, action: () => unknown) {
    return <Button type="button" variant="outline" className="min-h-11" onClick={async () => { if (await confirm(label, description)) action(); }}>{label}</Button>;
  }
  function open(name: string, host = "", nav = false) {
    setMessage(""); setError(""); setChosenHost(host); setShowNav(nav); setSection(name);
    if (name === "操作记录") void audit();
  }
  function close() {
    running.current?.abort();
    setVaultKey(undefined); setProbeSession(""); setIssued(""); setEntries(undefined);
    setSection(""); setMessage(""); setError(""); onDismiss?.();
  }
  const host = inventory?.hosts.find(h => h.id === chosenHost);
  const linked = inventory?.workspaces.filter(item => item.workspace.host_id === chosenHost) || [];
  const routes = inventory?.routes?.filter(r => r.targets?.includes(chosenHost) || r.prefix?.includes(chosenHost)) || [];
  const readable = inventory?.workspaces.filter(w => w.readers.some(p => p.kind === "user" && p.id === inventory.current_user)).map(w=>w.workspace) || [];
  function onAction(action: HostAction, id:string) {
    if(action==="浏览文件"){onOpenHost(id);return;}
    if (action === "断开") { void mutate("hosts/" + encodeURIComponent(id) + "/disconnect","POST"); return; }
    if (action === "连接" && inventory?.routes?.some(r=>r.targets.includes(id))) {
      const spaces = readable.filter(w=>w.host_id===id);
      if (spaces.length===1) onOpen(spaces[0].id);
      else open("工作空间",id);
      return;
    }
    const saved=inventory?.hosts.find(h=>h.id===id);
    if(action==="连接" && (saved?.saved_user || saved?.profile && !inventory?.vault_profiles?.some(v=>v.host_id===id))){
      void run(async signal=>{
        const result=await call<ProbeResult>(signal,"hosts/"+encodeURIComponent(id)+"/password-login","POST",{mode:saved?.saved_user ? "saved" : "agent",connect_files:true});
        if(signal.aborted)return;
        if(result.targets[0]?.status==="verified"){connected(id);return;}
        open("连接",id);
        setError(probeStatusNames[result.targets[0]?.status || ""] || "连接失败，请重新登录");
      });
      return;
    }
    open(action,id);
  }
  function connected(id:string) {
    setInventory(prev => prev && ({...prev, connected_hosts:[...new Set([...(prev.connected_hosts || []),id])]}));
    close();onOpenHost(id);
  }
  const feedback = <>{message && <p role="status" className="text-sm">{message}</p>}
    {error && <p role="alert" className="text-sm text-destructive">{error}</p>}</>;
  const loading = error ? <Button variant="outline" onClick={() => void refresh()}>重新加载</Button>
    : <p role="status" className="text-sm text-muted-foreground">正在读取连接…</p>;
  const title = showNav ? "远程设置" : chosenHost ? (section === "读取身份" ? "编辑" : section) + " · " + chosenHost : section;
  return <>
    {!externalSection && <fieldset className="min-w-0 space-y-3" disabled={busy}>
      {inventory ? <HostConnections hosts={inventory.hosts} connected={inventory.connected_hosts || []}
        workspaces={readable} onOpen={onOpen} onAction={onAction}
        onAdd={()=>open("新建 SSH 连接")} onSettings={()=>open("工作空间","",true)}/> : loading}
      {!section && feedback}
    </fieldset>}
    <Dialog open={!!section} title={title} className={showNav ? "h-[44rem] max-w-6xl" : "max-w-xl"}
      closeDisabled={busy && !showNav} onOpenChange={close}>
      {!inventory ? loading : <fieldset disabled={busy} className={showNav ? "grid min-w-0 gap-5 md:grid-cols-[12rem_minmax(0,1fr)]" : "min-w-0"} aria-busy={busy}>
        {showNav && <SettingsNav section={section} change={name=>open(name,"",true)}/>}
        <div className="min-w-0 space-y-4">
        {showNav && <header className="flex justify-between gap-2"><div><h3 className="font-semibold">{section}</h3><p className="text-sm text-muted-foreground">{sectionHint(section)}</p></div>
          <Button variant="ghost" size="icon" aria-label="刷新当前设置" onClick={()=>void (section==="操作记录" ? audit() : refresh())}><RefreshCcw className="size-4"/></Button>
        </header>}
        {section === "新建 SSH 连接" && <NewConnection hosts={inventory.hosts} add={addHost} onSaved={close} onConnected={connected}/>}
        {section === "连接" && host && <HostPasswordLogin id={host.id} username={host.profile?.username || inventory.vault_profiles?.find(p=>p.host_id===host.id)?.username} onConnected={connected}/>}
        {(section === "编辑" || section === "读取身份") && host && <div className="flex gap-2 border-b pb-2">
          <Button size="sm" variant={section==="编辑" ? "secondary":"ghost"} aria-pressed={section==="编辑"} onClick={()=>open("编辑",host.id)}>基本信息</Button>
          <Button size="sm" variant={section==="读取身份" ? "secondary":"ghost"} aria-pressed={section==="读取身份"} onClick={()=>open("读取身份",host.id)}>SSH 密钥登录</Button>
        </div>}
        {section === "编辑" && host && <>{host.saved_user && <div className="flex flex-wrap items-center justify-between gap-2"><span className="text-sm">已记住账号 {host.saved_user}</span><Button variant="outline" onClick={()=>void mutate("hosts/"+encodeURIComponent(host.id)+"/saved-login","DELETE")}>忘记登录</Button></div>}
          <EditConnection host={host} save={async address=>{
          if(address===host.address || await mutate(`hosts/${encodeURIComponent(host.id)}`,"PUT",{previous_address:host.address,address})) close();
        }}/></>}
        {section === "读取身份" && host && <>
          <p className="text-sm text-muted-foreground">后台作业、智能体和跳板路线使用此身份。密码登录可以直接在列表中点「连接」。</p>
          <Edit key={JSON.stringify(host.profile)} title="保存读取身份" submit={async f => {
            if(!field(f,"host_key")){setError("请先获取服务器主机指纹");return false;}
            const saved=await mutate(`hosts/${encodeURIComponent(host.id)}/profile`,"PUT",Object.fromEntries(f));
            if(saved) close();
            return saved;
          }}>
            <Text name="username" label="远端只读用户名" value={host.profile?.username}/>
            <HostFingerprint key={host.id} host={host.id} known={host.profile?.host_key}/>
            <ProfileIdentity profile={host.profile} credentials={inventory.credentials || []}/>
          </Edit>
        </>}
        {section === "删除" && host && <>
          <p className="break-all text-sm">{host.id} · {host.address}</p>
          {routes.length ? <><p className="text-sm">以下路线正在使用此连接，请先调整或移除路线。</p>
            <ul className="list-inside list-disc text-sm">{routes.map(r=><li key={r.id}>{r.id}</li>)}</ul>
            <Button onClick={()=>open("跳板与路线","",true)}>管理路线</Button></>
            : <><p className="text-sm">将从非空小队移除此 SSH 连接及其登录配置。远程服务器上的文件会保留。</p>
              {linked.length>0 && <><p className="text-sm font-medium">同时移除以下工作空间登记及其访问权限</p>
                <ul className="divide-y rounded-lg border px-3">{linked.map(({workspace:w})=><li key={w.id} className="break-all py-2 text-sm">{w.id} · {w.root}</li>)}</ul></>}
              <div className="flex justify-end gap-2"><Button variant="outline" onClick={close}>取消</Button>
                <Button variant="destructive" onClick={async()=>{
                  const removed=await mutate(`hosts/${encodeURIComponent(host.id)}/remove`,"POST",{address:host.address,workspaces:linked.map(w=>w.workspace)});
                  if(removed) close();
                }}>确认删除</Button></div></>}
        </>}
        {section === "保存的登录方式" && <>
          <VaultKey unlocked={!!vaultKey} select={setVaultKey}/>
          <ProbeVault confirm={confirm} hosts={inventory.hosts} profiles={inventory.vault_profiles || []} vaultKey={vaultKey} mutate={mutate}/>
        </>}
        {section === "跳板与路线" && <RouteReview hosts={inventory.hosts} routes={inventory.routes || []} confirm={confirm}
          advanced={<>
            <CheckOption label="复用本次会话的跳板连接（空闲 30 秒后释放）" checked={!!probeSession} onChange={enabled => setProbeSession(enabled ? Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, "0")).join("") : "")}/>
            {!!inventory.vault_profiles?.length && <VaultKey unlocked={!!vaultKey} select={setVaultKey}/>}
          </>}
          save={r=>mutate(`routes/${encodeURIComponent(r.id)}`,"PUT",r)}
          remove={r=>mutate(`routes/${encodeURIComponent(r.id)}/remove`,"POST",{revision:r.revision})}
          probe={async (prefix,targets,maxJumps,route) => {
          let result: ProbeResult | undefined;
          const ok = await run(async signal => {
            const needsKey = inventory.vault_profiles?.some(p => [...prefix,...targets].includes(p.host_id));
            if(needsKey && (!vaultKey || !window.isSecureContext)) throw new Error("请通过 HTTPS 或本机回环地址打开页面并选择解锁文件");
            const path = route ? {route:route.id,revision:route.revision,targets} : {prefix,targets,max_jumps:maxJumps};
            result = await call<ProbeResult>(signal,"route-probe","POST",{...path,vault_key:needsKey && vaultKey ? encodeBytes(vaultKey) : undefined});
          });
          return ok ? result : undefined;
        }} review={async (nodes,maxJumps) => {
          let result: ReviewResult | undefined;
          const ok = await run(async signal => {
            result = await call<ReviewResult>(signal,"route-review","POST",{nodes,max_jumps:maxJumps});
          });
          return ok ? result : undefined;
        }} />}
        {section === "SSH 密钥" && <>
          <Edit title="登记 SSH 凭证" submit={f => mutate("credentials","POST",Object.fromEntries(f))}>
            <Text name="id" label="凭证 ID"/>
            <Text name="fingerprint" label="SSH Agent 公钥指纹" placeholder="SHA256:…"/>
          </Edit>
          {(inventory.credentials || []).map(c => {
            const endpoint = `credentials/${encodeURIComponent(c.id)}`;
            const bound = inventory.hosts.filter(h => h.profile?.credential_id === c.id).map(h => h.id);
            return <Disclosure key={c.id} title={c.id + " · v" + c.version + " · " + (c.revoked ? "已撤销" : "可用")}>
              <p className="break-all font-mono text-sm">{c.fingerprint}</p>
              <p className="break-all text-sm">绑定主机：{bound.join("、") || "无"}</p>
              {!c.revoked && <>
                <CheckSigner key={c.version} check={async () => {
                  let result: SignerStatus | undefined;
                  const ok = await run(async signal => {
                    result = await call<SignerStatus>(signal,`${endpoint}/status`);
                    if (result.version !== c.version) throw new Error("凭证版本已变更，请刷新目录。");
                  });
                  return ok ? result : undefined;
                }}/>
                <Edit title="轮换公钥" submit={async f => await confirm("轮换公钥", `轮换 ${c.id} 并中断使用旧身份的读取？`) ? mutate(endpoint, "PUT", {fingerprint:field(f,"fingerprint"),version:c.version}) : false}>
                  <Text name="fingerprint" label="新公钥指纹" placeholder="SHA256:…"/>
                </Edit>
                {remove("撤销 SSH 凭证", `永久撤销 ${c.id} 并中断绑定主机的读取？`, () => mutate(`${endpoint}/revoke`, "POST", {version:c.version}))}
              </>}
            </Disclosure>;
          })}
        </>}
        {section === "工作空间" && <>
          {inventory.hosts.length === 0 ? <Button onClick={() => open("新建 SSH 连接")}>添加服务器</Button> :
            <WorkspaceSetup hosts={host ? [host] : inventory.hosts} preferredHost={chosenHost} existing={inventory.workspaces.map(item => item.workspace)}
              create={async w => {
                const saved = await run(async signal => { await call(signal, "workspaces", "POST", w); });
                if (saved) {close(); onOpen(w.id);}
              }}/>}
          {(host ? linked : inventory.workspaces).map(({workspace:w, readers}) => {
            const canRead = readers.some(p => p.kind === "user" && p.id === inventory.current_user);
            return <article key={w.id} className="space-y-3 border-t py-4">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="min-w-0"><h3 className="break-all font-medium">{w.id}</h3><p className="break-all text-sm text-muted-foreground">{w.host_id} · {w.root}</p></div>
                {canRead ? <Button variant="outline" onClick={() => {close(); onOpen(w.id);}}>打开工作空间</Button> :
                  <Button onClick={() => void mutate(`workspaces/${encodeURIComponent(w.id)}/grants`, "PUT", {subject:{kind:"user",id:inventory.current_user},allow:true})}>允许我访问</Button>}
              </div>
              <Disclosure title="共享与权限">
            <div className="mt-3 space-y-2"><Edit title="授予读取权限" submit={f => mutate(`workspaces/${encodeURIComponent(w.id)}/grants`,"PUT",{subject:Object.fromEntries(f),allow:true})}>
              <Kind agent/><Text name="id" label="主体 ID"/>
            </Edit>{readers.map(p => <div key={JSON.stringify(p)} className="flex flex-wrap items-center justify-between gap-2">{who(p)}
              {remove("撤销读取权限",`撤销 ${who(p)} 对 ${w.id} 的读取权限？`,() => mutate(`workspaces/${encodeURIComponent(w.id)}/grants`,"PUT",{subject:p,allow:false}))}</div>)}
            {readers.filter(p => p.kind === "user").map(p => {
              const enabled = inventory.editors?.some(g => g.workspace === w.id && g.user === p.id) ?? false;
              return <button key={p.id} className="block min-h-11 underline" onClick={() => void mutate(`workspaces/${encodeURIComponent(w.id)}/edit-grants`,"PUT",{user:p.id,allow:!enabled})}>{enabled ? "撤销" : "授予"} {p.id} 的文本编辑权限</button>;
            })}
            {remove("删除工作空间",`删除工作空间 ${w.id} 及其全部读取授权？`,() => mutate(`workspaces/${encodeURIComponent(w.id)}`,"DELETE"))}</div>
              </Disclosure>
            </article>;
          })}
        </>}
        {section === "作业限制" && inventory.job_policy && <Edit key={inventory.job_policy.revision} title="保存作业限制" submit={f =>
          mutate("job-policy","PUT",{parallel:Number(f.get("parallel")),quota:Number(f.get("quota")),revision:inventory.job_policy!.revision})}>
          <label className="grid gap-1 text-sm">实例并行作业数<Input type="number" name="parallel" min={1} max={8} defaultValue={inventory.job_policy.parallel} required/></label>
          <label className="grid gap-1 text-sm">每用户待处理作业上限<Input type="number" name="quota" min={1} max={512} defaultValue={inventory.job_policy.quota} required/></label>
        </Edit>}
        {section === "只读访问凭据" && <>
          <Edit title="签发只读凭据" submit={f => mutate("keys","POST",{id:field(f,"id"),ttl:field(f,"ttl"),subject:{kind:field(f,"kind"),id:field(f,"subject")}})}>
            <Text name="id" label="凭据 ID"/><Kind/><Text name="subject" label="主体 ID"/><Text name="ttl" label="有效期" value="24h"/>
          </Edit>
          {issued && <div role="status" className="space-y-2"><label className="block text-sm">新凭据（仅显示一次，请复制）<Input readOnly value={issued} onFocus={e => e.target.select()} /></label><Button variant="outline" onClick={() => setIssued("")}>已保存，隐藏凭据</Button></div>}
          {inventory.keys.map(k => <div key={k.id} className="flex flex-wrap items-center justify-between gap-2"><span>{k.id} · {who(k.subject)} · {new Date(k.expires*1000).toLocaleString()} 到期</span>
            {remove("注销凭据",`注销只读凭据 ${k.id}？`,() => mutate(`keys/${encodeURIComponent(k.id)}`,"DELETE"))}</div>)}
        </>}
        {section === "操作记录" && <div className="space-y-2">
          {entries?.length === 0 && <p>暂无审计记录。</p>}
          <ol className="divide-y">{entries?.map(e => <li key={e.sequence} className="break-all py-2 text-sm">#{e.sequence} · {new Date(e.at).toLocaleString()} · {e.actors.map(who).join(" / ")} · {e.action} · {e.resource}{e.subject && ` · ${who(e.subject)}`} · {e.outcome}</li>)}</ol>
          {more && <Button variant="outline" onClick={() => void audit(entries?.at(-1)?.sequence)}>更早的记录</Button>}
        </div>}
      </div>
    </fieldset>}
    {feedback}
    </Dialog>
    {dialog}
  </>;
}

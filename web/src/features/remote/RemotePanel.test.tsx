import { expect, test } from "bun:test";
import { JSDOM } from "jsdom";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { authExpiredEvent } from "@/lib/auth-session";
import { RemotePanel } from "./RemotePanel";

test("expired authentication clears workspaces and discards pending responses", async () => {
  const dom = new JSDOM("<!doctype html><div id='app'></div>", { url: "http://localhost/remote" });
  const originals = Object.fromEntries(["window", "document", "fetch", "IS_REACT_ACT_ENVIRONMENT"].map((key) => [key, Reflect.get(globalThis, key)]));
  let answer!: (value: Response) => void;
  Object.assign(globalThis, {
    window: dom.window, document: dom.window.document, IS_REACT_ACT_ENVIRONMENT: true,
    fetch: () => new Promise<Response>((resolve) => { answer = resolve; }),
  });
  const container = dom.window.document.getElementById("app")!;
  const root = createRoot(container);
  const reply = () => Response.json({ code: 0, data: [{ id: "one", host_id: "build", root: "/srv/docs" }] });
  try {
    await act(async () => root.render(<RemotePanel />));
    await act(async () => answer(reply()));
    expect(container.textContent).toContain("/srv/docs");
    await act(async () => container.querySelector("button")!.click());
    await act(async () => dom.window.dispatchEvent(new dom.window.Event(authExpiredEvent)));
    await act(async () => answer(reply()));
    expect(container.textContent).not.toContain("/srv/docs");
    expect(container.querySelector("[role=alert]")?.textContent).toContain("重新登录");
  } finally {
    await act(async () => root.unmount());
    Object.assign(globalThis, originals);
    dom.window.close();
  }
});

test("manager revokes the displayed subject on the selected workspace", async () => {
  const dom = new JSDOM("<!doctype html><div id='app'></div>", { url: "http://localhost/remote" });
  const originals = Object.fromEntries(["window", "document", "fetch", "Node", "IS_REACT_ACT_ENVIRONMENT"].map((key) => [key, Reflect.get(globalThis, key)]));
  const writes: unknown[] = [];
  Object.assign(globalThis, {
    window: dom.window, document: dom.window.document, Node: dom.window.Node, IS_REACT_ACT_ENVIRONMENT: true,
    fetch: async (path: string, options: RequestInit) => {
      if (options.method === "PUT") writes.push([path, JSON.parse(String(options.body))]);
      const groups = [{ workspace: { id: "shared" }, readers: [{ kind: "agent", id: "remote" }] }];
      return Response.json({ code: 0, data: path.endsWith("/grant-management") ? groups : [] });
    },
  });
  const container = dom.window.document.getElementById("app")!;
  const root = createRoot(container);
  try {
    await act(async () => root.render(<RemotePanel />));
    await act(async () => container.querySelector<HTMLButtonElement>("#remote-grant-workspace")!.click());
    const option = [...container.querySelectorAll<HTMLElement>("[role=option]")].find((el) => el.textContent === "shared")!;
    await act(async () => option.click());
    await act(async () => container.querySelector<HTMLButtonElement>("[aria-label='撤销 remote 的读取权限']")!.click());
    expect(writes).toEqual([["/api/fkteams/remote/workspaces/shared/read-grants", { subject: { kind: "agent", id: "remote" }, allow: false }]]);
  } finally {
    await act(async () => root.unmount());
    Object.assign(globalThis, originals);
    dom.window.close();
  }
});

test("signed-in owner manages hosts without a file and leaving management cancels pending work", async () => {
  const dom = new JSDOM("<!doctype html><div id='app'></div>", { url: "http://localhost/remote" });
  const originals = Object.fromEntries(["window","document","fetch","FormData","IS_REACT_ACT_ENVIRONMENT"].map(k => [k, Reflect.get(globalThis,k)]));
  let catalogReads = 0;
  const vaultKey = crypto.getRandomValues(new Uint8Array(32));
  const password = crypto.randomUUID();
  let vaultWrites=0;
  let route: {id:string;revision:string;prefix:string[];targets:string[];max_jumps:number} | undefined;
  let usedSavedRoute=false;
  let probeSession="";
  let releasedSession="";
  const vaultProfiles: {host_id:string;username:string;host_key:string;kind:string;revision:string}[] = [];
  Object.defineProperty(dom.window,"isSecureContext",{value:true});
  const hosts: {id:string;address:string;profile?:unknown}[] = [];
  const credentials: {id:string;fingerprint:string;version:number;revoked:boolean}[] = [];
  dom.window.confirm = () => true;
  Object.assign(globalThis, { window:dom.window, document:dom.window.document, FormData:dom.window.FormData, IS_REACT_ACT_ENVIRONMENT:true,
    fetch: async (path:string, init:RequestInit) => {
      let data: unknown = [];
      if (path.includes("/admin/")) {
        if (path.endsWith("/catalog")) catalogReads++;
        if (path.endsWith("/hosts/build/password-login")) {
          const input = JSON.parse(String(init.body));
          expect(input.username).toBe("reader");
          expect(atob(input.password) === password).toBe(true);
          data = {prefix: [], targets: [{id: "build", status: input.host_key === "verified-pin" ? "verified" : "host_key_required", offered_host_key: "verified-pin"}]};
        }
        if (path.endsWith("/hosts")) hosts.push(JSON.parse(String(init.body)));
        if (path.endsWith("/credentials")) credentials.push({...JSON.parse(String(init.body)),version:1,revoked:false});
        if (path.endsWith("/profile")) hosts[0].profile = JSON.parse(String(init.body));
        if (path.endsWith("/credentials/signer/status")) data={version:1,loaded:true,algorithm:"ssh-ed25519"};
        if (path.endsWith("/credentials/signer")) {
          const payload=JSON.parse(String(init.body));
          expect(payload.version).toBe(1);
          Object.assign(credentials[0], {version:2, fingerprint:payload.fingerprint});
        }
        if (path.endsWith("/credentials/signer/revoke")) {
          expect(JSON.parse(String(init.body)).version).toBe(2);
          Object.assign(credentials[0], {version:3, revoked:true});
        }
        if (path.endsWith("/probe-session/close")) releasedSession=new Headers(init.headers).get("X-Fkteams-Probe-Session") || "";
        if (path.endsWith("/route-probe")) {
          probeSession=new Headers(init.headers).get("X-Fkteams-Probe-Session") || "";
          const args=JSON.parse(String(init.body));
          if (args.route) {expect(args).toEqual({route:"direct",revision:route?.revision,targets:["build"]});usedSavedRoute=true;}
          else expect(args).toEqual({prefix:[],targets:["build"],max_jumps:3});
          data={prefix:[],targets:[{id:"build",status:"verified"}]};
        }
        if (path.endsWith("/route-review")) {
          expect(JSON.parse(String(init.body))).toEqual({nodes:["build","build"],max_jumps:3});
          data={valid:false,over_limit:false,steps:[{id:"build",issues:[]},{id:"build",issues:["repeated_node"]}]};
        }
        if (path.endsWith("/vault/build")) {
          vaultWrites++;
          const payload=JSON.parse(String(init.body));
          expect(atob(payload.secret)===password).toBe(true);
          expect(payload.vault_key===btoa(String.fromCharCode(...vaultKey))).toBe(true);
          vaultProfiles.splice(0,1,{host_id:"build",username:payload.username,host_key:payload.host_key,kind:payload.kind,revision:crypto.randomUUID()});
        }
        if(path.endsWith("/vault/build/remove")) {
          expect(JSON.parse(String(init.body)).revision===vaultProfiles[0].revision).toBe(true);
          vaultProfiles.splice(0,1);
        }
        if(path.endsWith("/routes/direct")) route={...JSON.parse(String(init.body)),revision:crypto.randomUUID()};
        if(path.endsWith("/routes/direct/remove")) route=undefined;
        if (path.endsWith("/catalog")) data={routes:route?[route]:[],hosts, credentials, vault_profiles:vaultProfiles,workspaces:[],keys:[],managers:[]};
      }
      return Response.json({code:0,data});
    },
  });
  const container = dom.window.document.getElementById("app")!;
  const root = createRoot(container);
  try {
    await act(async () => root.render(<RemotePanel/>));
    expect(catalogReads).toBe(0);
    expect(container.querySelector("input[type=file]")).toBeNull();
    await press("管理主机");
    expect(catalogReads).toBe(1);
    expect(container.querySelector("input[type=file]")).toBeNull();
    const form=container.querySelector<HTMLFormElement>("form")!;
    form.querySelector<HTMLInputElement>("[name=id]")!.value="build";
    form.querySelector<HTMLInputElement>("[name=address]")!.value="localhost:22";
    await act(async () => form.dispatchEvent(new dom.window.Event("submit",{bubbles:true,cancelable:true})));
    expect(hosts).toEqual([{id:"build",address:"localhost:22"}]);
    expect(container.textContent).toContain("localhost:22");
    async function press(label: string) {
      const button=[...container.querySelectorAll("button")].find(b=>b.textContent===label)!;
      await act(async()=>button.click());
    }
    async function advanced(label: string) {
      await act(async () => container.querySelector<HTMLButtonElement>('[aria-label="更多设置"][role="combobox"]')!.click());
      await press(label);
    }
    async function submit(label:string,values:Record<string,string>) {
      const form=[...container.querySelectorAll("form")].find(f=>f.querySelector("button")?.textContent===label)!;
      for(const [name,value] of Object.entries(values)) form.querySelector<HTMLInputElement>(`input[name="${name}"]`)!.value=value;
      await act(async()=>form.dispatchEvent(new dom.window.Event("submit",{bubbles:true,cancelable:true})));
    }
    await submit("验证 SSH 登录", {username: "reader", password});
    expect(container.textContent).toContain("首次连接，请核对主机指纹");
    await submit("已核对指纹，验证登录", {});
    expect(container.textContent).toContain("SSH 密码登录成功");
    expect(container.querySelector<HTMLInputElement>('input[name="password"]')?.value).toBe("");
    await advanced("SSH 凭证");
    await submit("登记 SSH 凭证",{id:"signer",fingerprint:"first"});
    await press("主机");
    const select=container.querySelector<HTMLSelectElement>('select[name="credential_id"]')!;
    await act(async()=>{select.value="signer";select.dispatchEvent(new dom.window.Event("change",{bubbles:true}));});
    await submit("保存读取身份",{username:"reader",host_key:"pin"});
    expect(hosts[0].profile).toEqual({username:"reader",host_key:"pin",credential_id:"signer"});
    await advanced("SSH 凭证");
    expect(container.textContent).toContain("绑定主机：build");
    await advanced("加密托管");
    const choose=container.querySelector<HTMLInputElement>("input[type=file]")!;
    Object.defineProperty(choose,"files",{value:[new File([vaultKey],"vault.key")]});
    await act(async()=>choose.dispatchEvent(new dom.window.Event("change",{bubbles:true})));
    const host=container.querySelector("select")!;
    await act(async()=>{host.value="build";host.dispatchEvent(new dom.window.Event("change",{bubbles:true}));});
    await submit("加密保存凭证",{username:"reader",host_key:"pin",password});
    expect(vaultProfiles).toHaveLength(1);
    expect(container.textContent?.includes(password)).toBe(false);
    await press("移除托管凭证");
    expect(vaultProfiles).toHaveLength(0);
    await advanced("SSH 凭证");
    await press("检查 Agent 加载状态");
    expect(container.textContent).toContain("已加载 · ssh-ed25519");
    await submit("轮换公钥",{fingerprint:"second"});
    expect(credentials[0].fingerprint).toBe("second");
    await press("撤销 SSH 凭证");
    expect(container.textContent).toContain("已撤销");
    await advanced("路线检查");
    await press("在目标前添加跳板");
    for (const input of container.querySelectorAll<HTMLSelectElement>("select[required]")) {
      await act(async()=>{input.value="build";input.dispatchEvent(new dom.window.Event("change",{bubbles:true}));});
    }
    await press("检查路线配置");
    expect(container.textContent).toContain("节点或登记地址重复");
    await press("移除");
    await act(async()=>container.querySelector<HTMLInputElement>("input[type=checkbox]")!.click());
    await press("实连验证");
    expect(probeSession).toMatch(/^[0-9a-f]{32}$/);
    expect(container.textContent).toContain("指纹和登录均已验证");
    const routeID=container.querySelector<HTMLInputElement>("details input")!;
    await act(async()=>{
      Object.getOwnPropertyDescriptor(dom.window.HTMLInputElement.prototype,"value")!.set!.call(routeID,"direct");
      routeID.dispatchEvent(new dom.window.Event("input",{bubbles:true}));
    });
    await press("保存路线");
    expect(route?.id).toBe("direct");
    const load=container.querySelector<HTMLSelectElement>("select")!;
    await act(async()=>{load.value="direct";load.dispatchEvent(new dom.window.Event("change",{bubbles:true}));});
    await press("实连验证");expect(usedSavedRoute).toBe(true);
    await press("删除路线");expect(route).toBeUndefined();
    await advanced("加密托管");
    const hostPicker = container.querySelector("select")!;
    await act(async () => { hostPicker.value="build"; hostPicker.dispatchEvent(new dom.window.Event("change",{bubbles:true})); });
    const kindPicker = [...container.querySelectorAll("select")].find(el=>[...el.options].some(o=>o.value==="private_key"))!;
    await act(async () => {kindPicker.value="private_key";kindPicker.dispatchEvent(new dom.window.Event("change",{bubbles:true}));});
    const saving = [...container.querySelectorAll("form")].find(f=>f.querySelector("[name=private_key]"))!;
    // jsdom 的文件输入使用 FormData 构造时的 File 对象。
    let finish!: (bytes:ArrayBuffer)=>void;
    const slowFile = new File([new Uint8Array(1)],"private.key");
    Object.defineProperty(slowFile,"arrayBuffer",{value:()=>new Promise<ArrayBuffer>(resolve=>{finish=resolve;})});
    const NativeFormData=dom.window.FormData;
    Object.assign(globalThis,{FormData:class extends NativeFormData {
      override get(name:string) {return name==="private_key" ? slowFile : super.get(name);}
    }});
    await act(async () => saving.dispatchEvent(new dom.window.Event("submit",{bubbles:true,cancelable:true})));
    expect(typeof finish).toBe("function");
    await press("返回工作空间");
    await act(async()=>finish(new ArrayBuffer(32)));
    expect(vaultWrites).toBe(1);
    expect(releasedSession===probeSession).toBe(true);
    expect(vaultProfiles).toHaveLength(0);
    expect(container.textContent).not.toContain("localhost:22");
    expect(container.querySelector("input[type=file]")).toBeNull();
  } finally {
    await act(async () => root.unmount());
    Object.assign(globalThis,originals);
    dom.window.close();
  }
});

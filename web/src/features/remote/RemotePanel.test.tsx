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

test("owner uses the credential picker, registers a host and locks the inventory", async () => {
  const dom = new JSDOM("<!doctype html><div id='app'></div>", { url: "http://localhost/remote" });
  const originals = Object.fromEntries(["window","document","fetch","FormData","IS_REACT_ACT_ENVIRONMENT"].map(k => [k, Reflect.get(globalThis,k)]));
  const proof = crypto.randomUUID();
  const hosts: {id:string;address:string;profile?:unknown}[] = [];
  const credentials: {id:string;fingerprint:string;version:number;revoked:boolean}[] = [];
  dom.window.confirm = () => true;
  Object.assign(globalThis, { window:dom.window, document:dom.window.document, FormData:dom.window.FormData, IS_REACT_ACT_ENVIRONMENT:true,
    fetch: async (path:string, init:RequestInit) => {
      let data: unknown = [];
      if (path.includes("/admin/")) {
        expect(new Headers(init.headers).get("X-Fkteams-Remote-Owner")).toBe(proof);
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
        if (path.endsWith("/route-probe")) {
          expect(JSON.parse(String(init.body))).toEqual({prefix:[],targets:["build"],max_jumps:3});
          data={prefix:[],targets:[{id:"build",status:"verified"}]};
        }
        if (path.endsWith("/route-review")) {
          expect(JSON.parse(String(init.body))).toEqual({nodes:["build","build"],max_jumps:3});
          data={valid:false,over_limit:false,steps:[{id:"build",issues:[]},{id:"build",issues:["repeated_node"]}]};
        }
        if (path.endsWith("/catalog")) data={hosts, credentials, workspaces:[],keys:[],managers:[]};
      }
      return Response.json({code:0,data});
    },
  });
  const container = dom.window.document.getElementById("app")!;
  const root = createRoot(container);
  try {
    await act(async () => root.render(<RemotePanel/>));
    const input=container.querySelector<HTMLInputElement>("input[type=file]")!;
    Object.defineProperty(input,"files",{value:[new File([proof],"remote-owner.key")]});
    await act(async () => input.dispatchEvent(new dom.window.Event("change",{bubbles:true})));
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
    async function submit(label:string,values:Record<string,string>) {
      const form=[...container.querySelectorAll("form")].find(f=>f.querySelector("button")?.textContent===label)!;
      for(const [name,value] of Object.entries(values)) form.querySelector<HTMLInputElement>(`input[name="${name}"]`)!.value=value;
      await act(async()=>form.dispatchEvent(new dom.window.Event("submit",{bubbles:true,cancelable:true})));
    }
    await press("SSH 凭证");
    await submit("登记 SSH 凭证",{id:"signer",fingerprint:"first"});
    await press("主机");
    const select=container.querySelector<HTMLSelectElement>('select[name="credential_id"]')!;
    await act(async()=>{select.value="signer";select.dispatchEvent(new dom.window.Event("change",{bubbles:true}));});
    await submit("保存读取身份",{username:"reader",host_key:"pin"});
    expect(hosts[0].profile).toEqual({username:"reader",host_key:"pin",credential_id:"signer"});
    await press("SSH 凭证");
    expect(container.textContent).toContain("绑定主机：build");
    await press("检查 Agent 加载状态");
    expect(container.textContent).toContain("已加载 · ssh-ed25519");
    await submit("轮换公钥",{fingerprint:"second"});
    expect(credentials[0].fingerprint).toBe("second");
    await press("撤销 SSH 凭证");
    expect(container.textContent).toContain("已撤销");
    await press("路线检查");
    await press("在目标前添加跳板");
    for (const input of container.querySelectorAll<HTMLSelectElement>("select[required]")) {
      await act(async()=>{input.value="build";input.dispatchEvent(new dom.window.Event("change",{bubbles:true}));});
    }
    await press("检查路线配置");
    expect(container.textContent).toContain("节点或登记地址重复");
    await press("移除");
    await press("实连验证");
    expect(container.textContent).toContain("指纹和登录均已验证");
    await act(async () => [...container.querySelectorAll("button")].find(b => b.textContent==="锁定管理")!.click());
    expect(container.textContent).not.toContain("localhost:22");
    expect(container.querySelector("input[type=file]")).not.toBeNull();
  } finally {
    await act(async () => root.unmount());
    Object.assign(globalThis,originals);
    dom.window.close();
  }
});

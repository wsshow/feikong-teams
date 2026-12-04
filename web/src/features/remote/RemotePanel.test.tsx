import { expect, test } from "bun:test";
import { JSDOM } from "jsdom";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { authExpiredEvent } from "@/lib/auth-session";
import { installDialogStub } from "@/test/dialog";
import { RemoteTerminal } from "./RemoteTerminal";
import { RemotePanel } from "./RemotePanel";

test("expired authentication clears workspaces and discards pending responses", async () => {
  const dom = new JSDOM("<!doctype html><div id='app'></div>", { url: "http://localhost/remote" });
  installDialogStub(dom);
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
    await act(async () => [...container.querySelectorAll("button")].find(b => b.textContent === "文件浏览")!.click());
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
  installDialogStub(dom);
  const originals = Object.fromEntries(["window", "document", "fetch", "Node", "IS_REACT_ACT_ENVIRONMENT"].map((key) => [key, Reflect.get(globalThis, key)]));
  const writes: unknown[] = [];
  Object.assign(globalThis, {
    window: dom.window, document: dom.window.document, Node: dom.window.Node, IS_REACT_ACT_ENVIRONMENT: true,
    fetch: async (path: string, options: RequestInit) => {
      if (options.method === "PUT") writes.push([path, JSON.parse(String(options.body))]);
      const groups = [{ workspace: { id: "shared" }, readers: [{ kind: "agent", id: "remote" }] }];
      return Response.json({ code: 0, data: path.endsWith("/grant-management") ? groups : path.endsWith("/catalog") ? {hosts:[],workspaces:[],routes:[]} : [] });
    },
  });
  const container = dom.window.document.getElementById("app")!;
  const root = createRoot(container);
  try {
    await act(async () => root.render(<RemotePanel />));
    await act(async () => [...container.querySelectorAll("button")].find(b => b.textContent === "文件浏览")!.click());
    await act(async () => [...container.querySelectorAll("button")].find(b => b.textContent === "管理共享访问")!.click());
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
  installDialogStub(dom);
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
  let savedLogins=0;
  const hosts: {id:string;address:string;profile?:unknown;saved_user?:string}[] = [];
  const credentials: {id:string;fingerprint:string;version:number;revoked:boolean}[] = [];
  Object.assign(globalThis, { window:dom.window, document:dom.window.document, FormData:dom.window.FormData, IS_REACT_ACT_ENVIRONMENT:true,
    fetch: async (path:string, init:RequestInit) => {
      let data: unknown = [];
      if (path.includes("/admin/")) {
        if (path.endsWith("/catalog")) catalogReads++;
        if(path.includes("/hosts/build/directory?")) data={entries:[]};
        if(path.includes("/host-key?")) data={fingerprint:"pin"};
        if (path.endsWith("/hosts/build/password-login")) {
          const input = JSON.parse(String(init.body));
          expect(input.connect_files).toBe(true);
          if(input.mode==="saved"){
            expect(input).toEqual({mode:"saved",connect_files:true});savedLogins++;
            data={targets:[{id:"build",status:"verified"}]};
          } else {
          expect(input.username).toBe("reader");
          expect(atob(input.password) === password).toBe(true);
          data = {prefix: [], targets: [{id: "build", status: input.host_key === "verified-pin" ? "verified" : "host_key_required", offered_host_key: "verified-pin"}]};
          if(input.remember && input.host_key==="verified-pin")hosts[0].saved_user="reader";
          }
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
    expect(catalogReads).toBe(1);
    expect(container.querySelector("input[type=file]")).toBeNull();
    await press("新建连接");
    expect(catalogReads).toBe(1);
    expect(container.querySelector("input[type=file]")).toBeNull();
    async function press(label: string) {
      const scope = [...container.querySelectorAll("dialog[open]")].at(-1) || container;
      const button=[...scope.querySelectorAll("button")].find(b=>(b.textContent===label || b.getAttribute("aria-label")===label) && !b.closest("[hidden]") && b.getAttribute("role") !== "combobox")!;
      await act(async()=>button.click());
    }
    async function pick(label: string, option: string) {
      await act(async () => container.querySelector<HTMLButtonElement>('[role="combobox"][aria-label="' + label + '"]')!.click());
      const item = [...container.querySelectorAll<HTMLButtonElement>('[role="option"]')].find(b => b.textContent === option)!;
      await act(async () => item.click());
    }
    async function submit(label:string,values:Record<string,string>) {
      const form=[...container.querySelectorAll("form")].find(f=>f.querySelector("button[type=submit]")?.textContent===label)!;
      for(const [name,value] of Object.entries(values)) form.querySelector<HTMLInputElement>(`input[name="${name}"]`)!.value=value;
      await act(async()=>form.dispatchEvent(new dom.window.Event("submit",{bubbles:true,cancelable:true})));
    }
    (container.querySelector('input[name="remember"]') as HTMLInputElement).checked=true;
    await submit("保存并连接", {address: "localhost", id: "build", username: "reader", password});
    expect(hosts).toEqual([{id:"build",address:"localhost:22"}]);
    expect(container.textContent).toContain("localhost:22");
    expect(container.textContent).toContain("首次连接，请核对主机指纹");
    await submit("已核对指纹，连接服务器", {});
    expect(container.querySelector("[aria-label='目录浏览']")).not.toBeNull();
    expect(container.querySelector('input[name="password"]')).toBeNull();
    await press("SSH 连接");
    await press("连接");
    expect(savedLogins).toBe(1);
    expect(container.querySelector("[aria-label='目录浏览']")).not.toBeNull();
    await press("SSH 连接");
    await press("远程设置");
    await press("SSH 密钥");
    await submit("登记 SSH 凭证",{id:"signer",fingerprint:"first"});
    await press("关闭");
    await press("编辑");
    await press("SSH 密钥登录");
    await pick("签名身份", "signer · v1");
    await submit("保存读取身份",{username:"reader"});
    expect(hosts[0].profile).toEqual({username:"reader",host_key:"pin",credential_id:"signer"});
    await press("远程设置");
    await press("SSH 密钥");
    await press("signer · v1 · 可用");
    expect(container.textContent).toContain("绑定主机：build");
    await press("保存的登录方式");
    const choose=container.querySelector<HTMLInputElement>("input[type=file]")!;
    Object.defineProperty(choose,"files",{value:[new File([vaultKey],"vault.key")]});
    await act(async()=>choose.dispatchEvent(new dom.window.Event("change",{bubbles:true})));
    await pick("选择托管主机", "build");
    await submit("加密保存凭证",{username:"reader",password});
    expect(vaultProfiles).toHaveLength(1);
    expect(container.textContent?.includes(password)).toBe(false);
    await press("移除托管凭证");
    await press("取消");
    expect(vaultProfiles).toHaveLength(1);
    await press("移除托管凭证");
    await press("确认移除托管凭证");
    expect(vaultProfiles).toHaveLength(0);
    await press("SSH 密钥");
    await press("signer · v1 · 可用");
    await press("检查 Agent 加载状态");
    expect(container.textContent).toContain("已加载 · ssh-ed25519");
    await submit("轮换公钥",{fingerprint:"second"});
    await press("确认轮换公钥");
    expect(credentials[0].fingerprint).toBe("second");
    await press("撤销 SSH 凭证");
    await press("确认撤销 SSH 凭证");
    expect(container.textContent).toContain("已撤销");
    await press("跳板与路线");
    await press("添加跳板");
    await pick("跳板 1", "build");
    await pick("目标主机", "build");
    await press("检查路线配置");
    expect(container.textContent).toContain("节点或登记地址重复");
    await press("移除");
    await press("高级连接选项");
    await press("复用本次会话的跳板连接（空闲 30 秒后释放）");
    await press("测试连接");
    expect(probeSession).toMatch(/^[0-9a-f]{32}$/);
    expect(container.textContent).toContain("指纹和登录均已验证");
    await press("保存与管理路线");
    const routeID=container.querySelector<HTMLInputElement>("input[name=routeName]")!;
    await act(async()=>{
      Object.getOwnPropertyDescriptor(dom.window.HTMLInputElement.prototype,"value")!.set!.call(routeID,"direct");
      routeID.dispatchEvent(new dom.window.Event("input",{bubbles:true}));
    });
    await press("保存路线");
    expect(route?.id).toBe("direct");
    await pick("已保存路线", "direct");
    await press("测试连接");expect(usedSavedRoute).toBe(true);
    await press("删除路线");await press("确认删除路线");expect(route).toBeUndefined();
    await press("保存的登录方式");
    await pick("选择托管主机", "build");
    await pick("认证方式", "私钥文件");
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
    await press("关闭");
    await act(async()=>finish(new ArrayBuffer(32)));
    expect(vaultWrites).toBe(1);
    expect(releasedSession===probeSession).toBe(true);
    expect(vaultProfiles).toHaveLength(0);
    expect(container.textContent).toContain("localhost:22");
    expect(container.querySelector("input[type=file]")).toBeNull();
  } finally {
    await act(async () => root.unmount());
    Object.assign(globalThis,originals);
    dom.window.close();
  }
});

test("saving an address alone works without a secure context and keeps existing connection IDs", async () => {
  const dom = new JSDOM("<!doctype html><main></main>", { url: "http://localhost/remote" });
  installDialogStub(dom);
  const originals = Object.fromEntries(["window", "document", "fetch", "FormData", "IS_REACT_ACT_ENVIRONMENT"].map(k => [k, Reflect.get(globalThis, k)]));
  const hosts = [{id: "server", address: "example.org:2222"}];
  const writes: string[] = [];
  Object.assign(globalThis, {
    window: dom.window, document: dom.window.document, FormData: dom.window.FormData, IS_REACT_ACT_ENVIRONMENT: true,
    fetch: async (path: string, init: RequestInit) => {
      if (init.method === "POST") writes.push(path);
      if (path.endsWith("/admin/hosts")) hosts.push(JSON.parse(String(init.body)));
      if (path.endsWith("/hosts/server-2") && init.method==="PUT") {
        expect(JSON.parse(String(init.body)).previous_address).toBe("server:22");
        hosts[1].address=JSON.parse(String(init.body)).address;
      }
      if (path.endsWith("/hosts/server-2/remove")) {
        expect(JSON.parse(String(init.body))).toEqual({address:"server:2222",workspaces:[]});
        hosts.splice(1,1);
      }
      return Response.json({code: 0, data: path.endsWith("/catalog") ? {hosts, workspaces: [], credentials: [], keys: []} : []});
    },
  });
  const container = dom.window.document.querySelector("main")!;
  const root = createRoot(container);
  async function click(label: string) {
    const button = [...container.querySelectorAll("button")].find(b => b.textContent === label && !b.closest("[hidden]"))!;
    await act(async () => button.click());
  }
  try {
    await act(async () => root.render(<RemotePanel/>));
    await click("新建连接");
    const address = container.querySelector<HTMLInputElement>("input[name=address]")!;
    address.value = "server:2222";
    await click("仅保存连接");
    expect(writes).toEqual([]);
    expect(container.querySelector('[role="alert"]')?.textContent).toContain("端口单独填写");
    address.value = "server";
    await click("仅保存连接");
    expect(hosts[1]).toEqual({id: "server-2", address: "server:22"});
    await click("新建连接");
    container.querySelector<HTMLInputElement>("input[name=address]")!.value = "2001:db8::2";
    await click("仅保存连接");
    expect(hosts[2]).toEqual({id: "2001-db8-2", address: "[2001:db8::2]:22"});
    expect(writes).toEqual(Array(2).fill("/api/fkteams/remote/admin/hosts"));
    const row = () => container.querySelector('li[aria-label="server-2"]')!;
    const inRow = async (name:string) => {
      const button = [...row().querySelectorAll("button")].find(b=>b.textContent===name)!;
      await act(async()=>button.click());
    };
    await inRow("编辑");
    expect(container.querySelector<HTMLInputElement>("dialog input[name=address]")?.value).toBe("server");
    container.querySelector<HTMLInputElement>("dialog input[name=port]")!.value = "2222";
    await click("保存连接");
    expect(row().textContent).toContain("server:2222");
    await inRow("删除");
    expect(container.querySelector("dialog[open]")?.textContent).toContain("server:2222");
    await click("取消");
    expect(row()).not.toBeNull();
    await inRow("删除");
    await click("确认删除");
    expect(row()).toBeNull();
    expect(hosts).toHaveLength(2);
  } finally {
    await act(async () => root.unmount());
    Object.assign(globalThis, originals);
    dom.window.close();
  }
});

test("a directory becomes a visible workspace and files can be opened without typing paths", async () => {
  const dom = new JSDOM("<!doctype html><main></main>", {url: "http://localhost/remote"});
  installDialogStub(dom);
  const globals = Object.fromEntries(["window","document","fetch","FormData","IS_REACT_ACT_ENVIRONMENT"].map(key => [key, Reflect.get(globalThis,key)]));
  const spaces: {id: string; host_id: string; root: string}[] = [];
  const requests: string[] = [];
  let connected = false;
  Object.defineProperty(dom.window, "isSecureContext", {value:true});
  Object.assign(globalThis, {
    window: dom.window, document: dom.window.document, FormData: dom.window.FormData, IS_REACT_ACT_ENVIRONMENT: true,
    fetch: async (url: string, init: RequestInit) => {
      requests.push(url);
      const path = new URL(url, "http://localhost");
      let data: unknown = [];
      if (path.pathname.endsWith("/admin/catalog")) {
        data = {current_user:"owner", hosts:[{id:"server",address:"localhost:22"}], workspaces:[], credentials:[], keys:[]};
      } else if (path.pathname.endsWith("/admin/workspaces")) {
        spaces.push(JSON.parse(String(init.body)));
      } else if (path.pathname.endsWith("/remote/workspaces")) {
        data = spaces;
      } else if (path.pathname.endsWith("/password-login")) {
        expect(JSON.parse(String(init.body)).connect_files).toBe(true);
        connected = true;
        data = {targets:[{id:"server",status:"verified"}]};
      } else if (path.pathname.endsWith("/directory")) {
        if (!connected) return Response.json({code:428,message:"连接服务器后即可浏览此工作空间。"},{status:428});
        data = {entries: path.searchParams.get("path") === "docs"
          ? [{name:"note.md",directory:false,size:4}]
          : [{name:"docs",directory:true,size:0}]};
      } else if (path.pathname.endsWith("/text")) {
        data = {content:"note",version:"v1",can_edit:false};
      }
      return Response.json({code:0,data});
    },
  });
  const view = dom.window.document.querySelector("main")!;
  const root = createRoot(view);
  async function click(label: string) {
    const button = [...view.querySelectorAll("button")].find(b => !b.closest("[hidden]") && (b.getAttribute("aria-label") === label || b.textContent === label))!;
    await act(async () => button.click());
  }
  try {
    await act(async () => root.render(<RemotePanel/>));
    await click("共享目录");
    view.querySelector<HTMLInputElement>("input[name=root]")!.value = "/srv/project";
    await click("添加并打开");
    expect(spaces).toEqual([{id:"project",host_id:"server",root:"/srv/project"}]);
    expect(requests.some(path => path.includes("/grants"))).toBe(false);
    await click("登录服务器");
    view.querySelector<HTMLInputElement>("input[name=username]")!.value = "reader";
    view.querySelector<HTMLInputElement>("input[name=password]")!.value = crypto.randomUUID();
    await click("连接服务器");
    await click("进入目录 docs");
    await click("预览文件 note.md");
    expect(view.querySelector("textarea")?.value).toBe("note");
    expect(view.querySelector("textarea")?.readOnly).toBe(true);
    await click("关闭");
    await click("根目录");
    expect(view.querySelector("textarea")).toBeNull();
    expect(view.querySelector('[aria-label="进入目录 docs"]')).not.toBeNull();
  } finally {
    await act(async () => root.unmount());
    Object.assign(globalThis, globals);
    dom.window.close();
  }
});

test("terminal displays live text and drops it when permission expires", async () => {
  const dom = new JSDOM("<main></main>", { url: "http://localhost/remote" });
  const originals = Object.fromEntries(["window", "document", "fetch", "IS_REACT_ACT_ENVIRONMENT"].map(key => [key, Reflect.get(globalThis, key)]));
  const requests: string[] = [];
  let poll: (() => void) | undefined;
  dom.window.setTimeout = ((callback: () => void) => { poll = callback; return 1; }) as typeof dom.window.setTimeout;
  Object.assign(globalThis, {
    window: dom.window, document: dom.window.document, IS_REACT_ACT_ENVIRONMENT: true,
    fetch: async (url: string) => {
      requests.push(url);
      if (requests.length === 3) return Response.json({message:"授权已撤销"}, {status:403});
      return Response.json({code:0, data:{revision:String(requests.length), items:[{id:1, command:"uptime", started_at:1000,
        finished: requests.length === 2, exit_code:requests.length === 2 ? 0 : undefined, output:"<b>远端内容</b>"}]}});
    },
  });
  const main = dom.window.document.querySelector("main")!;
  const root = createRoot(main);
  try {
    await act(async () => root.render(<RemoteTerminal workspace={{id:"docs",host_id:"build",root:"/srv/docs"}}/>));
    expect(requests[0]).toBe("/api/fkteams/remote/admin/workspaces/docs/terminal?after=");
    expect(main.textContent).toContain("执行中");
    expect(main.querySelector("pre")?.textContent).toBe("<b>远端内容</b>");
    expect(main.querySelector("b")).toBeNull();
    await act(async () => { poll?.(); });
    expect(main.textContent).toContain("退出码 0");
    await act(async () => { poll?.(); });
    expect(main.textContent).not.toContain("远端内容");
    expect(main.querySelector("[role=alert]")?.textContent).toBe("授权已撤销");
  } finally {
    await act(async () => root.unmount());
    Object.assign(globalThis, originals);
    dom.window.close();
  }
});


test("server file rows open previews and distinguish unsupported files from access errors", async () => {
  const dom = new JSDOM("<main></main>", { url: "http://localhost/remote" });
  installDialogStub(dom);
  const originals = Object.fromEntries(["window", "document", "fetch", "IS_REACT_ACT_ENVIRONMENT"].map((key) => [key, Reflect.get(globalThis, key)]));
  const reads: string[] = [];
  const files = ["note.txt", "binary.dat", "large.img", "denied.txt"];
  Object.assign(globalThis, {
    window: dom.window, document: dom.window.document, IS_REACT_ACT_ENVIRONMENT: true,
    fetch: async (url: string) => {
      const request = new URL(url, "http://localhost");
      if (request.pathname.endsWith("/file")) {
        const path = request.searchParams.get("path")!;
        reads.push(path);
        if (path === "/note.txt") return new Response("<b>plain text</b>");
        if (path === "/binary.dat") return new Response(new Uint8Array([0, 255]));
        if (path === "/large.img") return Response.json({ message: "文件超过远程读取大小限制" }, { status: 413 });
        return Response.json({ message: "工作空间不可访问" }, { status: 403 });
      }
      const data = request.pathname.endsWith("/connected-hosts") ? ["server"]
        : request.pathname.endsWith("/directory") ? { entries: files.map((name) => ({ name, directory: false, size: 4 })) }
        : request.pathname.endsWith("/catalog") ? { hosts: [], workspaces: [], routes: [] } : [];
      return Response.json({ code: 0, data });
    },
  });
  const view = dom.window.document.querySelector("main")!;
  const root = createRoot(view);
  async function click(label: string) {
    const button = [...view.querySelectorAll("button")].find((item) => item.getAttribute("aria-label") === label || item.textContent === label)!;
    await act(async () => button.click());
  }
  try {
    await act(async () => root.render(<RemotePanel />));
    await click("文件浏览");
    expect(view.textContent).not.toContain("服务器文件");
    expect(view.textContent).not.toContain("连接设置");
    expect(view.textContent).not.toContain("按路径打开文件");
    await click("预览文件 note.txt");
    expect(view.querySelector("dialog[open] pre")?.textContent).toBe("<b>plain text</b>");
    expect(view.querySelector("dialog[open] pre b")).toBeNull();
    await click("关闭");
    await click("预览文件 binary.dat");
    expect(view.querySelector("dialog[open] [role=status]")?.textContent).toContain("不支持文本预览");
    expect(view.querySelector("dialog[open]")?.textContent).toContain("下载文件");
    await click("关闭");
    await click("预览文件 large.img");
    expect(view.querySelector("dialog[open] [role=status]")?.textContent).toContain("文件过大，不支持预览");
    await click("关闭");
    await click("预览文件 denied.txt");
    expect(view.querySelector("dialog[open] [role=alert]")?.textContent).toBe("工作空间不可访问");
    expect(reads).toEqual(files.map((name) => "/" + name));
  } finally {
    await act(async () => root.unmount());
    Object.assign(globalThis, originals);
    dom.window.close();
  }
});

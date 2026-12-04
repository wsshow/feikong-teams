import { expect, test } from "bun:test";
import { JSDOM } from "jsdom";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { authExpiredEvent } from "@/lib/auth-session";
import { installDialogStub } from "@/test/dialog";
import { RemoteTerminal } from "./RemoteTerminal";
async function remotePanel() {
  const { RemotePanel } = await import("./RemotePanel");
  return <RemotePanel />;
}

test("expired authentication clears SSH connections and discards pending responses", async () => {
  const dom = new JSDOM("<main></main>", { url: "http://localhost/remote" });
  installDialogStub(dom);
  const originals = Object.fromEntries(["window", "document", "fetch", "IS_REACT_ACT_ENVIRONMENT"].map((key) => [key, Reflect.get(globalThis, key)]));
  let answer!: (value: Response) => void;
  Object.assign(globalThis, {
    window: dom.window, document: dom.window.document, IS_REACT_ACT_ENVIRONMENT: true,
    fetch: (path: string) => path.endsWith("/connected-hosts")
      ? new Promise<Response>((resolve) => { answer = resolve; })
      : Promise.resolve(Response.json({ code: 0, data: { hosts: [], credentials: [], routes: [] } })),
  });
  const view = dom.window.document.querySelector("main")!;
  const root = createRoot(view);
  try {
    await act(async () => root.render(await remotePanel()));
    await act(async () => answer(Response.json({ code: 0, data: ["server"] })));
    expect(view.textContent).toContain("SSH 连接");
    await act(async () => view.querySelector("button")!.click());
    await act(async () => dom.window.dispatchEvent(new dom.window.Event(authExpiredEvent)));
    await act(async () => answer(Response.json({ code: 0, data: ["server"] })));
    expect(view.textContent).not.toContain("SSH 连接");
    expect(view.querySelector("[role=alert]")?.textContent).toContain("重新登录");
  } finally {
    await act(async () => root.unmount());
    Object.assign(globalThis, originals);
    dom.window.close();
  }
});

test("host rows show effective jump hosts under the address in connection order", async () => {
  const dom = new JSDOM("<main></main>", { url: "http://localhost/remote" });
  installDialogStub(dom);
  const originals = Object.fromEntries(["window", "document", "fetch", "IS_REACT_ACT_ENVIRONMENT"].map(k => [k, Reflect.get(globalThis, k)]));
  const hosts = ["edge", "relay", "gateway", "app", "db"].map(id => ({id, address: id + ".test:22"}));
  const routes = [
    {targets: ["gateway"], prefix: ["edge", "relay"]},
    {targets: ["app", "db"], prefix: ["edge", "gateway"]},
  ];
  Object.assign(globalThis, {
    window: dom.window, document: dom.window.document, IS_REACT_ACT_ENVIRONMENT: true,
    fetch: async (path: string) => Response.json({code: 0, data: path.endsWith("/catalog") ? {hosts, routes} : []}),
  });
  const view = dom.window.document.querySelector("main")!;
  const root = createRoot(view);
  try {
    await act(async () => root.render(await remotePanel()));
    function details(id: string) {
      return [...view.querySelectorAll(`li[aria-label="${id}"] p`)].map(p => p.textContent);
    }
    expect(details("edge")).toEqual(["edge.test:22"]);
    expect(details("gateway")).toEqual(["gateway.test:22", "经 edge → relay"]);
    for (const id of ["app", "db"]) {
      expect(details(id)).toEqual([id + ".test:22", "经 edge → relay → gateway"]);
    }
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
  let auditedHost="";
  const vaultProfiles: {host_id:string;username:string;host_key:string;kind:string;revision:string}[] = [];
  Object.defineProperty(dom.window,"isSecureContext",{value:true});
  let savedLogins=0;
  const hosts: {id:string;address:string;jumps?:string[];profile?:unknown;saved_user?:string}[] = [];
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
        if (path.endsWith("/hosts")) {
          const input=JSON.parse(String(init.body));
          hosts.push(input);
          if(input.jumps.length) route={id:"via",revision:crypto.randomUUID(),prefix:input.jumps,targets:[input.id],max_jumps:input.jumps.length};
        }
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
        if(path.includes("/audit?")) auditedHost=new URL(path,"http://localhost").searchParams.get("host") || "";
        if(path.endsWith("/hosts/internal") && init.method==="PUT"){
          const input=JSON.parse(String(init.body));
          expect(input.route_revision).toBe(route?.revision || "");
          route=input.jumps.length ? {id:"via",revision:crypto.randomUUID(),prefix:input.jumps,targets:["internal"],max_jumps:input.jumps.length} : undefined;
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
        if (path.endsWith("/catalog")) data={routes:route?[route]:[],hosts, credentials, vault_profiles:vaultProfiles,workspaces:[],keys:[],managers:[]};
      }
      return Response.json({code:0,data});
    },
  });
  const container = dom.window.document.getElementById("app")!;
  const root = createRoot(container);
  try {
    await act(async () => root.render(await remotePanel()));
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
    expect(hosts).toEqual([{id:"build",address:"localhost:22",jumps:[]}]);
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
    expect(container.textContent).not.toContain("远程设置");
    await press("编辑");
    await press("登录方式");
    await press("管理签名身份");
    await submit("登记 SSH 凭证",{id:"signer",fingerprint:"first"});
    await press("SSH 密钥登录");
    await pick("签名身份", "signer · v1");
    await submit("保存读取身份",{username:"reader"});
    expect(hosts[0].profile).toEqual({username:"reader",host_key:"pin",credential_id:"signer"});
    await press("编辑");
    await press("登录方式");
    await press("管理签名身份");
    await press("signer · v1 · 可用");
    expect(container.textContent).toContain("绑定主机：build");
    await press("保存的登录方式");
    const choose=container.querySelector<HTMLInputElement>("input[type=file]")!;
    Object.defineProperty(choose,"files",{value:[new File([vaultKey],"vault.key")]});
    await act(async()=>choose.dispatchEvent(new dom.window.Event("change",{bubbles:true})));
    await submit("加密保存凭证",{username:"reader",password});
    expect(vaultProfiles).toHaveLength(1);
    expect(container.textContent?.includes(password)).toBe(false);
    await press("移除托管凭证");
    await press("取消");
    expect(vaultProfiles).toHaveLength(1);
    await press("移除托管凭证");
    await press("确认移除托管凭证");
    expect(vaultProfiles).toHaveLength(0);
    await press("检查 Agent 加载状态");
    expect(container.textContent).toContain("已加载 · ssh-ed25519");
    await submit("轮换公钥",{fingerprint:"second"});
    await press("确认轮换公钥");
    expect(credentials[0].fingerprint).toBe("second");
    await press("撤销 SSH 凭证");
    await press("确认撤销 SSH 凭证");
    expect(container.textContent).toContain("已撤销");
    await press("操作记录");
    expect(auditedHost).toBe("build");
    await press("关闭");
    await press("新建连接");
    await press("添加跳板机");
    await pick("跳板机 1","build");
    const form=container.querySelector("dialog[open] form")!;
    form.querySelector<HTMLInputElement>("input[name=address]")!.value="private.test";
    form.querySelector<HTMLInputElement>("input[name=id]")!.value="internal";
    const saveOnly=form.querySelector<HTMLButtonElement>("button[value=save]")!;
    await act(async()=>form.dispatchEvent(new dom.window.SubmitEvent("submit",{bubbles:true,cancelable:true,submitter:saveOnly})));
    expect(hosts.at(-1)).toEqual({id:"internal",address:"private.test:22",jumps:["build"]});
    const internalDetails = () => [...container.querySelectorAll('li[aria-label="internal"] p')].map(p => p.textContent);
    expect(internalDetails()).toEqual(["private.test:22", "经 build"]);
    const editInternal=async()=>{
      const row=container.querySelector('li[aria-label="internal"]')!;
      await act(async()=>[...row.querySelectorAll("button")].find(b=>b.textContent==="编辑")!.click());
    };
    await editInternal();
    expect(container.querySelector('[role=combobox][aria-label="跳板机 1"]')?.textContent).toContain("build");
    await press("移除跳板机 1");
    await submit("保存连接",{});
    expect(route).toBeUndefined();
    expect(internalDetails()).toEqual(["private.test:22"]);
    await editInternal();
    await press("添加跳板机");
    await pick("跳板机 1","build");
    await submit("保存连接",{});
    expect(route?.prefix).toEqual(["build"]);
    await press("编辑");
    await press("登录方式");
    await press("保存的登录方式");
    const reloadKey=container.querySelector<HTMLInputElement>("input[type=file]")!;
    Object.defineProperty(reloadKey,"files",{value:[new File([vaultKey],"vault.key")]});
    await act(async()=>reloadKey.dispatchEvent(new dom.window.Event("change",{bubbles:true})));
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
  const hosts: {id:string;address:string;jumps?:string[]}[] = [{id: "server", address: "example.org:2222"}];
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
        expect(JSON.parse(String(init.body))).toEqual({address:"server:2222"});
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
    await act(async () => root.render(await remotePanel()));
    await click("新建连接");
    const address = container.querySelector<HTMLInputElement>("input[name=address]")!;
    address.value = "server:2222";
    await click("仅保存连接");
    expect(writes).toEqual([]);
    expect(container.querySelector('[role="alert"]')?.textContent).toContain("端口单独填写");
    address.value = "server";
    await click("仅保存连接");
    expect(hosts[1]).toEqual({id: "server-2", address: "server:22",jumps:[]});
    await click("新建连接");
    container.querySelector<HTMLInputElement>("input[name=address]")!.value = "2001:db8::2";
    await click("仅保存连接");
    expect(hosts[2]).toEqual({id: "2001-db8-2", address: "[2001:db8::2]:22",jumps:[]});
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
    await act(async () => root.render(<RemoteTerminal host="build"/>));
    expect(requests[0]).toBe("/api/fkteams/remote/admin/hosts/build/terminal?after=");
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
    await act(async () => root.render(await remotePanel()));
    await click("文件浏览");
    expect(view.textContent).not.toContain("服务器文件");
    expect(view.textContent).not.toContain("作业记录");
    expect(view.textContent).not.toContain("共享目录");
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

test("file browsing uploads into the current directory and syncs a file after confirmation", async () => {
  const dom = new JSDOM("<main></main>", { url: "http://localhost/remote" });
  installDialogStub(dom);
  const originals = Object.fromEntries(["window", "document", "fetch", "IS_REACT_ACT_ENVIRONMENT"].map((key) => [key, Reflect.get(globalThis, key)]));
  const writes: unknown[] = [];
  const directories: string[] = [];
  Object.assign(globalThis, {
    window: dom.window, document: dom.window.document, IS_REACT_ACT_ENVIRONMENT: true,
    fetch: async (path: string, init: RequestInit) => {
      const url = new URL(path, "http://localhost");
      let data: unknown = [];
      if (url.pathname.endsWith("/connected-hosts")) data = ["source", "target"];
      if (url.pathname.endsWith("/catalog")) data = { hosts: [], credentials: [], routes: [] };
      if (url.pathname.endsWith("/directory")) {
        const dir = url.searchParams.get("path")!;
        directories.push(dir);
        data = { entries: dir === "/" ? [{ name: "docs", directory: true }] : [{ name: "original.bin", directory: false, size: 4 }] };
      }
      if (url.pathname.endsWith("/file/upload")) {
        const form = init.body as FormData;
        writes.push(["upload", form.get("path"), await (form.get("file") as File).text()]);
      }
      if (url.pathname.endsWith("/file/sync")) {
        writes.push(["sync", JSON.parse(String(init.body))]);
        data = { version: "checked-version", overwrite: true, identical: false, size: 4 };
      }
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
    await act(async () => root.render(await remotePanel()));
    await click("文件浏览");
    await click("进入目录 docs");
    const input = view.querySelector("input[type=file]")!;
    Object.defineProperty(input, "files", { value: [new File(["data"], "local.bin")] });
    await act(async () => input.dispatchEvent(new dom.window.Event("change", { bubbles: true })));
    expect(directories).toEqual(["/", "/docs", "/docs"]);
    expect(view.textContent).toContain("已上传 local.bin");
    expect(view.querySelector("[aria-label='下载 original.bin']")).not.toBeNull();
    await click("同步 original.bin");
    await click("检查目标");
    expect(view.querySelector("dialog[open] [role=status]")?.textContent).toContain("覆盖目标文件");
    expect(writes).toEqual([
      ["upload", "/docs/local.bin", "data"],
      ["sync", { path: "/docs/original.bin", target_host: "target", target_path: "/docs/original.bin" }],
    ]);
    await click("确认覆盖");
    expect(writes.at(-1)).toEqual([
      "sync", { path: "/docs/original.bin", target_host: "target", target_path: "/docs/original.bin", version: "checked-version" },
    ]);
    expect(view.querySelector("dialog[open] [role=status]")?.textContent).toBe("同步完成。");
  } finally {
    await act(async () => root.unmount());
    Object.assign(globalThis, originals);
    dom.window.close();
  }
});

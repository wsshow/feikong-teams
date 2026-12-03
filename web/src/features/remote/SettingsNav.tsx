import { Activity, FolderOpen, Gauge, KeyRound, Route, Server, ShieldCheck, Vault } from "lucide-react";
import { Select } from "@/components/ui/select";
import { Disclosure } from "./RemoteControls";
import { cn } from "@/lib/cn";

const groups = [
  { title: "连接与文件", items: [
    { name: "SSH 连接", icon: Server, hint: "连接服务器后，即可打开它的工作空间。" },
    { name: "工作空间", icon: FolderOpen, hint: "把服务器上的目录添加到远程首页。" },
    { name: "跳板与路线", icon: Route, hint: "选择要连接的服务器。需要经过其他主机时，可以按顺序添加跳板。" },
  ] },
  { title: "身份与访问", items: [
    { name: "SSH 密钥", icon: KeyRound, hint: "登记 SSH Agent 中的公钥，供后台作业、智能体和跳板路线使用。" },
    { name: "保存的登录方式", icon: Vault, hint: "加密保存密码或私钥，供重复测试 SSH 路线时使用。" },
    { name: "只读访问凭据", icon: ShieldCheck, hint: "为需要读取远程文件的客户端签发限时凭据。" },
  ] },
  { title: "运行管理", items: [
    { name: "作业限制", icon: Gauge, hint: "设置可同时运行和排队等待的核验作业数量。" },
    { name: "操作记录", icon: Activity, hint: "查看远程操作的时间、对象和结果。" },
  ] },
];
const entries = groups.flatMap(g => g.items);
export function sectionHint(section: string) { return entries.find(e => e.name === section)?.hint; }
export function SettingsNav({section, change}: {section: string; change: (name: string) => void}) {
  const button = (item: typeof entries[number]) => {
    const {name, icon: Icon} = item;
    return <button key={name} type="button" aria-current={section === name ? "page" : undefined}
      className={cn("flex min-h-10 w-full items-center gap-2.5 rounded-lg px-3 text-left text-sm hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring", section === name && "bg-accent font-semibold text-primary")}
      onClick={() => change(name)}><Icon className="size-4 shrink-0" aria-hidden="true"/>{name}</button>;
  };
  return <nav aria-label="远程设置分类" className="min-w-0 md:border-r md:pr-4">
    <Select className="md:hidden" aria-label="设置分类" value={section} options={entries.map(e => e.name)} onChange={change}/>
    <div className="hidden space-y-3 md:block">
      <div>{groups[0].items.map(button)}</div>
      <Disclosure title="高级设置">
        {groups.slice(1).map(g => <div key={g.title}><p className="px-3 text-xs text-muted-foreground">{g.title}</p>{g.items.map(button)}</div>)}
      </Disclosure>
    </div>
  </nav>;
}

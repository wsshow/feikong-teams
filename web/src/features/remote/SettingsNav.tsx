import { Activity, KeyRound, Route, Vault } from "lucide-react";
import { Select } from "@/components/ui/select";
import { cn } from "@/lib/cn";

const entries = [
  { name: "跳板与路线", icon: Route, hint: "选择要连接的服务器。需要经过其他主机时，可以按顺序添加跳板。" },
  { name: "SSH 密钥", icon: KeyRound, hint: "登记 SSH Agent 中的公钥，用于服务器登录和跳板路线。" },
  { name: "保存的登录方式", icon: Vault, hint: "加密保存密码或私钥，供重复测试 SSH 路线时使用。" },
  { name: "操作记录", icon: Activity, hint: "查看远程操作的时间、对象和结果。" },
];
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
      {entries.map(button)}
    </div>
  </nav>;
}

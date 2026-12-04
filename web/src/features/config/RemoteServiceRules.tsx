import { Button } from "@/components/ui/button";
import type { RemoteServiceRule } from "@/types/config";
import { ConfigEditCard } from "./ConfigEditor";
import { SelectField, TextField } from "./ConfigFields";
import type { EditorProps } from "./configModel";

const actionLabels = {
  "*": "全部服务操作", start: "启动", reload: "重载", stop: "停止", restart: "重启",
  "try-restart": "仅重启运行中的服务", signal: "发送进程信号",
};

export function RemoteServiceRules({ draft, updateDraft, saving }: Pick<EditorProps, "draft" | "updateDraft" | "saving">) {
  const rules = draft.tools?.approval?.remote_service_rules || [];
  function setRules(nextRules: RemoteServiceRule[]) {
    updateDraft(next => {
      next.tools ??= {};
      next.tools.approval ??= {};
      next.tools.approval.remote_service_rules = nextRules;
    });
  }
  function edit(index: number, changes: Partial<RemoteServiceRule>) {
    setRules(rules.map((rule, i) => i === index ? { ...rule, ...changes } : rule));
  }
  return <ConfigEditCard editorKey="remote-service-rules" title="远程服务规则" description="管理助手对已连接服务器执行服务操作时的权限。"
    summary={[{ label: "自定义规则", value: rules.length + " 条" }]}>
    <section className="space-y-2" aria-label="内置规则">
      <h3 className="font-medium">内置规则</h3>
      <dl className="divide-y rounded-lg border px-3 text-sm">
        <div className="grid grid-cols-[6rem_1fr] gap-3 py-2"><dt>直接执行</dt><dd>查询状态、启动或重载普通应用服务</dd></div>
        <div className="grid grid-cols-[6rem_1fr] gap-3 py-2"><dt>管理员确认</dt><dd>停止或重启服务、发送信号，以及内置 SSH、网络、防火墙服务的变更</dd></div>
        <div className="grid grid-cols-[6rem_1fr] gap-3 py-2"><dt>管理员手动</dt><dd>整机关机、重启、休眠</dd></div>
      </dl>
    </section>
    <section className="mt-4 space-y-3" aria-label="自定义规则">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="font-medium">自定义规则</h3>
        <Button type="button" size="sm" variant="outline" disabled={saving}
          onClick={() => setRules([...rules, { host: "*", unit: "", action: "reload", decision: "confirm" }])}>添加规则</Button>
      </div>
      <p className="text-sm text-muted-foreground">服务器填连接 ID 或 *。服务名填规范单元名，支持 * 通配，例如 api-*.service。规则重叠时采用更严格的处理方式。</p>
      {rules.map((rule, i) => <fieldset key={i} disabled={saving} className="space-y-2 rounded-lg border px-3 pb-3">
        <legend className="px-1 text-sm">规则 {i + 1}</legend>
        <div className="grid gap-3 sm:grid-cols-2">
          <TextField label="服务器" value={rule.host} placeholder="例如 production" onChange={host => edit(i, { host })}/>
          <TextField label="服务名" value={rule.unit} placeholder="例如 nginx.service" onChange={unit => edit(i, { unit })}/>
          <SelectField label="操作" value={rule.action} options={Object.keys(actionLabels)} optionLabels={actionLabels} onChange={action => edit(i, { action })}/>
          <SelectField label="处理方式" value={rule.decision} options={["confirm", "manual"]}
            optionLabels={{ confirm: "管理员确认", manual: "仅管理员手动" }} onChange={decision => edit(i, { decision: decision === "manual" ? "manual" : "confirm" })}/>
        </div>
        <Button type="button" size="sm" variant="ghost" aria-label={`删除规则 ${i + 1}`} onClick={() => setRules(rules.filter((_, n) => n !== i))}>删除规则</Button>
      </fieldset>)}
    </section>
  </ConfigEditCard>;
}

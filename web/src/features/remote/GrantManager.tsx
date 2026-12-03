import { useEffect, useState } from "react";
import { APIError, get, put } from "@/api/client";
import { Dialog } from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { errorMessage } from "@/lib/errors";

interface Subject { kind: string; id: string }
interface Grants { workspace: { id: string }; readers: Subject[] }
const kindLabels: Record<string, string> = { user: "用户", agent: "智能体", client: "客户端" };

export function GrantManager({ onChanged }: { onChanged: () => void }) {
  const [open,setOpen] = useState(false);
  const [items, setItems] = useState<Grants[]>([]);
  const [selected, setSelected] = useState("");
  const [kind, setKind] = useState("user");
  const [id, setID] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    const controller = new AbortController();
    void get<Grants[]>("/api/fkteams/remote/grant-management", { signal: controller.signal, authFailure: "ignore" })
      .then((data) => { if (!controller.signal.aborted) setItems(data); })
      .catch((cause) => {
        if (!controller.signal.aborted && !(cause instanceof APIError && cause.status === 403)) setError(errorMessage(cause));
      });
    return () => controller.abort();
  }, []);

  async function change(subject: Subject, allow: boolean) {
    if (busy || !selected) return;
    setError("");
    setBusy(true);
    try {
      await put(`/api/fkteams/remote/workspaces/${encodeURIComponent(selected)}/read-grants`, { subject, allow });
      onChanged();
    } catch (cause) {
      setError(errorMessage(cause));
      setBusy(false);
    }
  }

  const group = items.find((item) => item.workspace.id === selected);
  if (!items.length && !error) return null;
  return <section className="mt-6 space-y-3 border-t pt-4" aria-label="共享管理">
    <Button variant="outline" onClick={()=>setOpen(true)}>管理共享访问</Button>
    <Dialog open={open} title="管理共享访问" onOpenChange={setOpen}><div className="space-y-3">
    {items.length > 0 && <div>
      <label htmlFor="remote-grant-workspace" className="block text-sm">管理工作空间</label>
      <Select id="remote-grant-workspace" value={selected} options={["", ...items.map((item) => item.workspace.id)]}
        optionLabels={{ "": "选择工作空间" }} onChange={setSelected} disabled={busy} />
    </div>}
    {group && <>
      <ul className="divide-y">
        {group.readers.map((subject) => <li key={JSON.stringify(subject)} className="flex items-center justify-between gap-2 py-1">
          <span className="break-all">{kindLabels[subject.kind]} · {subject.id}</span>
          <Button type="button" variant="outline" className="min-h-11" disabled={busy}
            aria-label={`撤销 ${subject.id} 的读取权限`} onClick={() => void change(subject, false)}>撤销</Button>
        </li>)}
      </ul>
      <form className="flex flex-wrap items-end gap-2" onSubmit={(event) => { event.preventDefault(); void change({ kind, id }, true); }}>
        <div><label htmlFor="remote-grant-kind" className="block text-sm">主体类型</label>
          <Select id="remote-grant-kind" value={kind} options={Object.keys(kindLabels)} optionLabels={kindLabels} onChange={setKind} disabled={busy} />
        </div>
        <div className="min-w-40 flex-1"><label htmlFor="remote-grant-id" className="block text-sm">主体 ID</label>
          <Input id="remote-grant-id" value={id} onChange={(event) => setID(event.target.value)} maxLength={128} required disabled={busy} />
        </div>
        <Button type="submit" className="min-h-11" disabled={busy || !id.trim()}>授予读取权限</Button>
      </form>
    </>}
    {error && <p role="alert">{error}</p>}
    </div></Dialog>
  </section>;
}

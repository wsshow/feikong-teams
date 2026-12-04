import { useEffect, useState } from "react";
import { get } from "@/api/client";
import { Button } from "@/components/ui/button";
import { errorMessage } from "@/lib/errors";

interface Props {
  host: string;
  known?: string;
  algorithm?: string;
}

export function HostFingerprint({ host, known, algorithm = "" }: Props) {
  const [revision, setRevision] = useState(0);
  const [value, setValue] = useState(known || "");
  const [error, setError] = useState("");

  useEffect(() => {
    setValue(known || "");
    setError("");
    if (known) return;
    const controller = new AbortController();
    const params = new URLSearchParams({ algorithm });
    void get<{ fingerprint: string }>(`/api/fkteams/remote/admin/hosts/${encodeURIComponent(host)}/host-key?${params}`, { signal: controller.signal })
      .then(result => { if (!controller.signal.aborted) setValue(result.fingerprint); })
      .catch(cause => { if (!controller.signal.aborted) setError(errorMessage(cause)); });
    return () => controller.abort();
  }, [host, known, algorithm, revision]);

  return <div className="grid gap-1 text-sm sm:col-span-2">
    <span>服务器主机指纹</span>
    <input name="host_key" type="hidden" value={value}/>
    {value && <>
      <code className="break-all">{value}</code>
      {!known && <label className="flex items-center gap-2"><input type="checkbox" required/>已核对服务器指纹</label>}
    </>}
    {error && <><p role="alert">{error}</p><label>手动输入已核对的主机指纹<input className="w-full rounded border p-2" required aria-label="手动输入已核对的主机指纹" onChange={e=>setValue(e.target.value.trim())}/></label><Button type="button" variant="outline" onClick={() => setRevision(n => n + 1)}>重新获取</Button></>}
    {!value && !error && <p role="status">正在获取主机指纹…</p>}
  </div>;
}

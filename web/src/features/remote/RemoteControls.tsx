import { useEffect, useId, useRef, useState, type ReactNode } from "react";
import { Check, ChevronDown, Upload } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Select } from "@/components/ui/select";
import { cn } from "@/lib/cn";

interface ChoiceProps {
  label: string;
  options: string[];
  labels?: Record<string, string>;
  name?: string;
  value?: string;
  defaultValue?: string;
  onChange?: (value: string) => void;
}
export function Choice({label, options, labels, name, value, defaultValue, onChange}: ChoiceProps) {
  const id = useId();
  const initial = defaultValue ?? options[0] ?? "";
  const [local, setLocal] = useState(initial);
  const hidden = useRef<HTMLInputElement>(null);
  useEffect(() => {
    const form = hidden.current?.form;
    const reset = () => setLocal(initial);
    form?.addEventListener("reset", reset);
    return () => form?.removeEventListener("reset", reset);
  }, [initial]);
  const selected = value ?? (options.includes(local) ? local : initial);
  return <div className="grid min-w-0 gap-1 text-sm">
    <label htmlFor={id}>{label}</label>
    <Select id={id} aria-label={label} options={options} optionLabels={labels} value={selected} onChange={next => { setLocal(next); onChange?.(next); }}/>
    {name && <input ref={hidden} type="hidden" name={name} value={selected}/>}
  </div>;
}

export function Disclosure({title, children, defaultOpen = false}: {title: string; children: ReactNode; defaultOpen?: boolean}) {
  const [open, setOpen] = useState(defaultOpen);
  const id = useId();
  return <div className="min-w-0 rounded-lg border">
    <Button type="button" variant="ghost" aria-expanded={open} aria-controls={id} className="h-auto min-h-10 w-full justify-between whitespace-normal px-3 text-left" onClick={() => setOpen(!open)}>
      <span className="min-w-0 break-all">{title}</span><ChevronDown aria-hidden="true" className={cn("size-4 shrink-0", open && "rotate-180")}/>
    </Button>
    <div id={id} hidden={!open} className="space-y-3 px-3 pb-3">{children}</div>
  </div>;
}

export function CheckOption({label, checked, onChange}: {label: string; checked: boolean; onChange: (value: boolean) => void}) {
  return <Button type="button" role="checkbox" aria-checked={checked} variant="ghost" className="h-auto min-h-9 justify-start whitespace-normal px-2 text-left" onClick={() => onChange(!checked)}>
    <span aria-hidden="true" className={cn("grid size-4 shrink-0 place-items-center rounded border border-input", checked && "border-primary bg-primary text-primary-foreground")}>{checked && <Check className="size-3"/>}</span>{label}
  </Button>;
}

export function FilePicker({label, name, onPick}: {label: string; name?: string; onPick?: (file: File) => void}) {
  const ref = useRef<HTMLInputElement>(null);
  const [fileName, setFileName] = useState("");
  useEffect(() => {
    const form = ref.current?.form;
    const reset = () => setFileName("");
    form?.addEventListener("reset", reset);
    return () => form?.removeEventListener("reset", reset);
  }, []);
  return <div className="flex flex-wrap items-center gap-2">
    <Button type="button" variant="outline" onClick={() => ref.current?.click()}><Upload aria-hidden="true" className="size-4"/>{label}</Button>
    <input hidden ref={ref} type="file" name={name} aria-label={label} onChange={e => {
      const file = e.target.files?.[0];
      if (onPick) { e.target.value = ""; if (file) onPick(file); }
      else setFileName(file?.name ?? "");
    }}/>
    {fileName && <span className="break-all text-sm text-muted-foreground">{fileName}</span>}
  </div>;
}

export type ConfirmAction = (title: string, description: string) => Promise<boolean>;
export function useConfirmAction() {
  const [prompt, setPrompt] = useState<{title: string; description: string}>();
  const pending = useRef<(accepted: boolean) => void>(undefined);
  useEffect(() => () => pending.current?.(false), []);
  const confirm: ConfirmAction = (title, description) => new Promise(resolve => {
    pending.current?.(false);
    pending.current = resolve;
    setPrompt({title, description});
  });
  function finish(accepted: boolean) {
    pending.current?.(accepted);
    pending.current = undefined;
    setPrompt(undefined);
  }
  const dialog = prompt && <Dialog open title={prompt.title} className="max-w-md" onOpenChange={() => finish(false)} footer={
    <div className="flex justify-end gap-2"><Button variant="outline" onClick={() => finish(false)}>取消</Button><Button onClick={() => finish(true)}>确认{prompt.title}</Button></div>
  }><p className="text-sm">{prompt.description}</p></Dialog>;
  return {confirm, dialog};
}

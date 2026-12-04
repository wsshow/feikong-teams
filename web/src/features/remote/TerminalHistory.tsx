import { useState } from "react";
import { History } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { RemoteTerminal } from "./RemoteTerminal";

export function TerminalHistory({ host }: { host: string }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button size="sm" variant="ghost" title="命令记录" aria-label="命令记录"
        aria-haspopup="dialog" onClick={() => setOpen(true)}>
        <History className="size-4" />
        <span className="hidden sm:inline">命令记录</span>
      </Button>
      <Dialog title="命令记录" open={open} onOpenChange={setOpen}>
        <RemoteTerminal key={host} host={host} />
      </Dialog>
    </>
  );
}

import { useState } from "react";
import { History } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Choice } from "./RemoteControls";
import { RemoteTerminal } from "./RemoteTerminal";

export interface HistoryWorkspace {
  id: string;
  host_id: string;
  root: string;
}

export function TerminalHistory({ host, spaces }: { host?: string; spaces: HistoryWorkspace[] }) {
  const [view, setView] = useState<"host" | "workspace" | null>(null);
  const [selected, setSelected] = useState("");
  const workspace =
    spaces.find((space) => space.id === selected) ??
    spaces.find((space) => space.host_id === host) ??
    spaces[0];
  return (
    <>
      <Button
        size="sm"
        variant="ghost"
        title="命令记录"
        aria-label="命令记录"
        aria-haspopup="dialog"
        onClick={() => setView(host ? "host" : "workspace")}
      >
        <History className="size-4" />
        <span className={host ? "hidden sm:inline" : undefined}>命令记录</span>
      </Button>
      <Dialog title="命令记录" open={view !== null} onOpenChange={() => setView(null)}>
        <div className="space-y-3">
          <div className="flex flex-wrap gap-1">
            {host && (
              <Button
                size="sm"
                variant={view === "host" ? "secondary" : "ghost"}
                aria-pressed={view === "host"}
                onClick={() => setView("host")}
              >
                主机命令记录
              </Button>
            )}
            {spaces.length > 0 && (
              <Button
                size="sm"
                variant={view === "workspace" ? "secondary" : "ghost"}
                aria-pressed={view === "workspace"}
                onClick={() => setView("workspace")}
              >
                工作空间命令记录
              </Button>
            )}
          </div>
          {view === "workspace" && workspace && (
            <>
              <Choice
                label="工作空间"
                options={spaces.map((space) => space.id)}
                value={workspace.id}
                onChange={setSelected}
              />
              <RemoteTerminal key={workspace.id} workspace={workspace} />
            </>
          )}
          {view === "host" && host && <RemoteTerminal workspace={{ id: "", host_id: host, root: "/" }} />}
        </div>
      </Dialog>
    </>
  );
}

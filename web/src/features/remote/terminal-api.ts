export interface TerminalInfo {
  id: string;
  name: string;
  host: string;
  user: string;
  started: number;
  ready: boolean;
  integrated: boolean;
  ended: boolean;
  control?: string;
  proposal?: { id: string; command: string };
  task?: string;
  last_task?: string;
}

export function terminalPath(host: string, id?: string) {
  const collection = "/api/fkteams/remote/admin/hosts/" + encodeURIComponent(host) + "/terminals";
  return id ? collection + "/" + encodeURIComponent(id) : collection;
}

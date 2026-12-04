interface ProbeStep { id: string; status: string; offered_host_key?: string; reused?: boolean }
export interface ProbeResult { prefix: ProbeStep[]; targets: ProbeStep[] }
export const probeStatusNames: Record<string, string> = {
  capacity: "跳板连接已满，请稍后重试", verified: "指纹和登录均已验证", identity_unavailable: "登录凭证不可用",
  sftp_unavailable: "SSH 登录成功，但服务器未能打开 SFTP 文件服务。请检查服务器的 SFTP 配置。",
  unreachable: "无法到达该节点或转发被拒绝", authentication_failed: "SSH 握手或登录失败",
  host_trust_unavailable: "无法读取非空小队服务端的 known_hosts 文件",
  host_key_changed: "主机指纹不匹配", timeout: "验证超时", disconnected: "连接已断开",
  unconfirmed: "上游检查超时，当前状态待确认", invalidated: "上游断开，验证已失效", skipped: "未尝试",
};

export interface StoredRoute { id: string; revision: string; max_jumps: number; prefix: string[]; targets: string[] }


export function connectionError(result: ProbeResult) {
  const jump = result.prefix?.find(step => step.status !== "verified");
  if (jump) return `跳板机 ${jump.id}：${probeStatusNames[jump.status] || "请检查登录方式"}`;
  return probeStatusNames[result.targets[0]?.status] || "连接失败，请检查目标主机的登录方式";
}

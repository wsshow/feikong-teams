// 按完整 UTF-8 字符截取最近的输出，避免宽屏长行或多字节日志挤占模型上下文。
export function terminalContext(text: string): string {
  const bytes = new TextEncoder().encode(text.trim());
  let start = Math.max(0, bytes.length - 4096);
  while ((bytes[start] & 0xc0) === 0x80) start++;
  return new TextDecoder().decode(bytes.subarray(start));
}

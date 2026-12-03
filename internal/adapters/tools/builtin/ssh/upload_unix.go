//go:build unix

package ssh

import "syscall"

// 防止刚通过类型检查的文件被 FIFO 替换时阻塞工作线程。
const uploadNonblock = syscall.O_NONBLOCK

package file

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// 同一份文件和十处修改，分别验证两种补丁格式与 git apply 的完整落盘结果。
func BenchmarkFilePatch(b *testing.B) {
	for _, size := range []int{100, 50000} {
		var input, want, numbered, bare strings.Builder
		header := "--- a/input.txt\n+++ b/input.txt\n"
		numbered.WriteString(header)
		bare.WriteString(header)
		for i := 1; i <= size; i++ {
			fmt.Fprintf(&input, "content-%06d baseline\n", i)
			if i%(size/10) != size/20 {
				fmt.Fprintf(&want, "content-%06d baseline\n", i)
				continue
			}
			fmt.Fprintf(&want, "content-%06d changed\n", i)
			fmt.Fprintf(&numbered, "@@ -%d,3 +%d,3 @@\n", i-1, i-1)
			bare.WriteString("@@\n")
			chunk := fmt.Sprintf(" content-%06d baseline\n-content-%06d baseline\n+content-%06d changed\n content-%06d baseline\n", i-1, i, i, i+1)
			numbered.WriteString(chunk)
			bare.WriteString(chunk)
		}
		for _, mode := range []string{"numbered", "context", "git"} {
			b.Run(fmt.Sprintf("%d/%s", size, mode), func(b *testing.B) {
				root := b.TempDir()
				ft, err := NewFileTools(root)
				if err != nil {
					b.Fatal(err)
				}
				patch := numbered.String()
				if mode == "context" {
					patch = bare.String()
				}
				if mode == "git" {
					if _, err := exec.LookPath("git"); err != nil {
						b.Skip("git unavailable")
					}
				}
				path := filepath.Join(root, "input.txt")
				for b.Loop() {
					b.StopTimer()
					if err := os.WriteFile(path, []byte(input.String()), 0644); err != nil {
						b.Fatal(err)
					}
					b.StartTimer()
					if mode == "git" {
						cmd := exec.CommandContext(b.Context(), "git", "apply", "--whitespace=nowarn", "-")
						cmd.Dir = root
						cmd.Stdin = strings.NewReader(patch)
						if out, err := cmd.CombinedOutput(); err != nil {
							b.Fatalf("%s: %v", out, err)
						}
					} else {
						resp, err := ft.FilePatch(b.Context(), &FilePatchRequest{Patch: patch})
						if err != nil || resp.ErrorMessage != "" {
							b.Fatalf("%+v %v", resp, err)
						}
					}
					b.StopTimer()
					got, err := os.ReadFile(path)
					if err != nil || string(got) != want.String() {
						b.Fatalf("unexpected file content: %v", err)
					}
					b.StartTimer()
				}
			})
		}
	}
}

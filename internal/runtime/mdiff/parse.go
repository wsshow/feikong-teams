package mdiff

import (
	"fmt"
	"strconv"
	"strings"
)

// ParseMultiFileDiff 解析 unified diff 格式文本，返回多文件 diff 结构
func ParseMultiFileDiff(text string) (*MultiFileDiff, error) {
	if strings.TrimSpace(text) == "" {
		return &MultiFileDiff{}, nil
	}

	// 统一换行符，移除 \r
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")

	lines := strings.Split(text, "\n")
	// 移除末尾空行
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	if len(lines) >= 2 && (lines[0] == "```diff" || lines[0] == "```") && lines[len(lines)-1] == "```" {
		lines = lines[1 : len(lines)-1]
	}
	var files []FileDiff
	i := 0

	for i < len(lines) {
		// 跳过空行
		if strings.TrimSpace(lines[i]) == "" {
			i++
			continue
		}

		if isGitMetadata(lines[i]) {
			if strings.HasPrefix(lines[i], "old mode ") || strings.HasPrefix(lines[i], "new mode ") || (strings.HasPrefix(lines[i], "new file mode ") && lines[i] != "new file mode 100644") {
				return nil, fmt.Errorf("line %d: file mode changes are unsupported by text patches", i+1)
			}
			i++
			continue
		}
		if !isFileHeader(lines, i) {
			return nil, fmt.Errorf("line %d: expected --- and +++ file headers", i+1)
		}

		fd, consumed, err := parseOneFileDiff(lines, i)
		if err != nil {
			return nil, fmt.Errorf("parse error at line %d: %w", i+1, err)
		}

		files = append(files, *fd)
		i += consumed
	}

	return &MultiFileDiff{Files: files}, nil
}

// ParseFileDiff 解析单个文件的 unified diff
func ParseFileDiff(text string) (*FileDiff, error) {
	mfd, err := ParseMultiFileDiff(text)
	if err != nil {
		return nil, err
	}
	if len(mfd.Files) == 0 {
		return &FileDiff{}, nil
	}
	return &mfd.Files[0], nil
}

func isFileHeader(lines []string, i int) bool {
	return i+1 < len(lines) && strings.HasPrefix(lines[i], "--- ") && strings.HasPrefix(lines[i+1], "+++ ")
}

func isGitMetadata(line string) bool {
	for _, prefix := range []string{"diff --git ", "index ", "old mode ", "new mode ", "new file mode ", "deleted file mode "} {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

// parseOneFileDiff 从 lines[start] 开始解析一个文件的 diff
// 返回解析结果和消耗的行数
func parseOneFileDiff(lines []string, start int) (*FileDiff, int, error) {
	if start+1 >= len(lines) {
		return nil, 0, fmt.Errorf("unexpected end of input")
	}

	oldName, err := headerPath(lines[start])
	if err != nil {
		return nil, 0, err
	}
	newName, err := headerPath(lines[start+1])
	if err != nil {
		return nil, 0, err
	}
	if (strings.HasPrefix(oldName, "a/") || oldName == "/dev/null") && (strings.HasPrefix(newName, "b/") || newName == "/dev/null") {
		oldName = strings.TrimPrefix(oldName, "a/")
		newName = strings.TrimPrefix(newName, "b/")
	}
	if oldName == "" || newName == "" {
		return nil, 0, fmt.Errorf("empty file path")
	}
	fd := &FileDiff{
		OldName: oldName,
		NewName: newName,
	}

	i := start + 2
	for i < len(lines) {
		// 如果遇到新的 --- 行，说明是下一个文件
		if isFileHeader(lines, i) || isGitMetadata(lines[i]) {
			break
		}

		// 解析 @@ 行
		if !strings.HasPrefix(lines[i], "@@") {
			if lines[i] == "" {
				i++
				continue
			}
			return nil, 0, fmt.Errorf("line %d: expected @@ before hunk body", i+1)
		}

		hunk, consumed, err := parseHunk(lines, i)
		if err != nil {
			return nil, 0, err
		}

		fd.Hunks = append(fd.Hunks, *hunk)
		i += consumed
	}

	return fd, i - start, nil
}

// headerPath 同时接受普通路径与 Git 为非 ASCII 字符生成的 C 风格引号。
func headerPath(line string) (string, error) {
	path, _, _ := strings.Cut(line[4:], "\t")
	if strings.HasPrefix(path, "\"") {
		decoded, err := strconv.Unquote(path)
		if err != nil {
			return "", fmt.Errorf("invalid quoted file path: %w", err)
		}
		return decoded, nil
	}
	return path, nil
}

// parseHunk 解析一个 hunk 块
func parseHunk(lines []string, start int) (*Hunk, int, error) {
	h := &Hunk{Unnumbered: strings.TrimSpace(lines[start]) == "@@"}
	var oldCount, newCount int
	if !h.Unnumbered {
		var err error
		h.OldStart, oldCount, h.NewStart, newCount, err = parseHunkHeader(lines[start])
		if err != nil {
			return nil, 0, fmt.Errorf("invalid hunk header at line %d: %w", start+1, err)
		}
	}
	i := start + 1
	for ; i < len(lines); i++ {
		line := lines[i]
		// 正文中的“--- 文本”和“+++ 文本”也可以是普通的删增行。
		nextFile := isFileHeader(lines, i) && i+2 < len(lines) && strings.HasPrefix(lines[i+2], "@@")
		if strings.HasPrefix(line, "@@") || nextFile || isGitMetadata(line) {
			break
		}
		if line == `\ No newline at end of file` {
			if len(h.Lines) == 0 {
				return nil, 0, fmt.Errorf("line %d: misplaced end-of-file marker", i+1)
			}
			h.Lines[len(h.Lines)-1].NoNewline = true
			continue
		}
		dl := DiffLine{Kind: OpEqual, Text: line}
		if line == "" {
			// 接受省略前缀的空行；有前缀的增删行始终以正文为准。
			if !h.Unnumbered && h.OldLines >= oldCount && h.NewLines >= newCount && (i+1 == len(lines) || isFileHeader(lines, i+1) || isGitMetadata(lines[i+1]) || strings.HasPrefix(lines[i+1], "@@")) {
				continue
			}
			if !h.Unnumbered && h.NewLines >= newCount && h.OldLines < oldCount {
				dl.Kind = OpDelete
			}
			if !h.Unnumbered && h.OldLines >= oldCount && h.NewLines < newCount {
				dl.Kind = OpInsert
			}
		} else {
			switch line[0] {
			case '-':
				dl.Kind, dl.Text = OpDelete, line[1:]
			case '+':
				dl.Kind, dl.Text = OpInsert, line[1:]
			case ' ':
				dl.Text = line[1:]
			}
		}
		if dl.Kind != OpInsert {
			h.OldLines++
		}
		if dl.Kind != OpDelete {
			h.NewLines++
		}
		h.Lines = append(h.Lines, dl)
	}
	return h, i - start, nil
}

// parseHunkHeader 解析 "@@ -oldStart,oldLines +newStart,newLines @@" 格式
func parseHunkHeader(header string) (oldStart, oldLines, newStart, newLines int, err error) {
	// 移除 @@ 标记
	header = strings.TrimPrefix(header, "@@")
	// 找到第二个 @@
	idx := strings.Index(header, "@@")
	if idx < 0 {
		return 0, 0, 0, 0, fmt.Errorf("expected closing @@")
	}
	header = header[:idx]
	header = strings.TrimSpace(header)

	parts := strings.Fields(header)
	if len(parts) != 2 || !strings.HasPrefix(parts[0], "-") || !strings.HasPrefix(parts[1], "+") {
		return 0, 0, 0, 0, fmt.Errorf("invalid hunk header format: %q", header)
	}

	// 解析 -oldStart,oldLines
	oldPart := strings.TrimPrefix(parts[0], "-")
	oldStart, oldLines, err = parseRange(oldPart)
	if err != nil {
		return 0, 0, 0, 0, fmt.Errorf("invalid old range: %w", err)
	}

	// 解析 +newStart,newLines
	newPart := strings.TrimPrefix(parts[1], "+")
	newStart, newLines, err = parseRange(newPart)
	if err != nil {
		return 0, 0, 0, 0, fmt.Errorf("invalid new range: %w", err)
	}

	return oldStart, oldLines, newStart, newLines, nil
}

// parseRange 解析 "start,count" 或 "start" 格式
func parseRange(s string) (start, count int, err error) {
	parts := strings.SplitN(s, ",", 2)
	start, err = strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, fmt.Errorf("invalid start: %w", err)
	}
	if len(parts) == 2 {
		count, err = strconv.Atoi(parts[1])
		if err != nil {
			return 0, 0, fmt.Errorf("invalid count: %w", err)
		}
	} else {
		count = 1
	}
	if start < 0 || count < 0 {
		return 0, 0, fmt.Errorf("negative range")
	}
	return start, count, nil
}

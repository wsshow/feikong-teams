package mdiff

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// ApplyError 表示应用 patch 时的错误
type ApplyError struct {
	File    string // 文件名
	HunkIdx int    // 出错的 hunk 索引（从0开始）
	Message string // 错误信息
}

func (e *ApplyError) Error() string {
	return fmt.Sprintf("patch %s hunk #%d: %s", e.File, e.HunkIdx+1, e.Message)
}

// PartialApplyError 表示 patch 部分应用成功
type PartialApplyError struct {
	File    string       // 文件名
	Applied int          // 成功应用的 hunk 数量
	Total   int          // 总 hunk 数量
	Errors  []ApplyError // 失败的 hunk 详情
}

func (e *PartialApplyError) Error() string {
	msgs := make([]string, 0, len(e.Errors))
	for i := range e.Errors {
		msgs = append(msgs, fmt.Sprintf("hunk #%d: %s", e.Errors[i].HunkIdx+1, e.Errors[i].Message))
	}
	return fmt.Sprintf("partial apply %s: %d/%d hunks applied, failures: %s",
		e.File, e.Applied, e.Total, strings.Join(msgs, "; "))
}

// ApplyHunks 将变更定位到同一份原始内容，再按实际位置合并。
func ApplyHunks(oldLines []string, hunks []Hunk) ([]string, error) {
	lines, _, err := mergeHunks(oldLines, oldLines, hunks, true, false)
	return lines, err
}

type locatedHunk struct {
	edits        []DiffLine
	index, start int
}

func mergeHunks(lines, original []string, hunks []Hunk, trailing, mixedEndings bool) ([]string, bool, error) {
	// 多个块都缺少准确行号时，一次扫描收集定位行的位置。
	patterns := make([][]string, len(hunks))
	anchors := make(map[string][]int)
	searches := 0
	capacity := len(lines)
	for i := range hunks {
		h := &hunks[i]
		pattern := extractOldLines(h)
		patterns[i] = pattern
		capacity += len(h.Lines) - len(pattern)
		if len(pattern) > 0 && (h.Unnumbered || !matchAt(lines, pattern, h.OldStart-1)) {
			searches++
			anchors[pattern[anchorLine(pattern)]] = nil
		}
	}
	if searches > 1 {
		for i, line := range lines {
			if positions, ok := anchors[line]; ok {
				anchors[line] = append(positions, i)
			}
		}
	} else {
		anchors = nil
	}
	var located []locatedHunk
	var failures []ApplyError
	for i := range hunks {
		h := &hunks[i]
		pos, err := locate(lines, patterns[i], h, anchors)
		if err != nil {
			failures = append(failures, ApplyError{HunkIdx: i, Message: err.Error()})
			continue
		}
		// 上下文用于定位。相邻块可以共享首尾上下文，只检查实际编辑范围的重叠。
		edits := h.Lines
		for len(edits) > 0 && edits[0].Kind == OpEqual && !edits[0].NoNewline {
			edits = edits[1:]
			pos++
		}
		for len(edits) > 0 && edits[len(edits)-1].Kind == OpEqual && !edits[len(edits)-1].NoNewline {
			edits = edits[:len(edits)-1]
		}
		located = append(located, locatedHunk{edits: edits, index: i, start: pos})
	}
	sort.SliceStable(located, func(i, j int) bool { return located[i].start < located[j].start })
	result := make([]string, 0, capacity)
	cursor, markedEnd := 0, -1
	hasMarker := false
	for _, change := range located {
		if change.start < cursor {
			return nil, false, &ApplyError{HunkIdx: change.index, Message: "overlaps another hunk; combine the two edits"}
		}
		result = append(result, original[cursor:change.start]...)
		cursor = change.start
		for _, dl := range change.edits {
			hasMarker = hasMarker || dl.NoNewline
			if dl.Kind != OpInsert && dl.NoNewline {
				if cursor != len(lines)-1 || trailing {
					return nil, false, &ApplyError{HunkIdx: change.index, Message: "old end-of-file marker does not match the file"}
				}
			}
			switch dl.Kind {
			case OpEqual:
				result = append(result, original[cursor])
				cursor++
			case OpDelete:
				cursor++
			case OpInsert:
				text := dl.Text
				if mixedEndings {
					// 新行沿用相邻原文的换行符，保留其余行的原始字节。
					neighbor := max(0, cursor-1)
					if strings.HasSuffix(original[neighbor], "\r") && !dl.NoNewline {
						text += "\r"
					}
				}
				result = append(result, text)
			}
			if dl.NoNewline && dl.Kind != OpDelete {
				if markedEnd >= 0 {
					return nil, false, fmt.Errorf("multiple new end-of-file markers")
				}
				markedEnd = len(result)
			}
		}
	}
	result = append(result, original[cursor:]...)
	if markedEnd >= 0 && markedEnd != len(result) {
		return nil, false, fmt.Errorf("new end-of-file marker precedes more content")
	}
	// 旧文件显式标记了末尾，且新文件未标记时，标准 diff 表示新增末尾换行。
	if hasMarker {
		trailing = markedEnd < 0
	}
	if len(failures) > 0 {
		if len(located) == 0 {
			return nil, false, &failures[0]
		}
		return result, trailing, &PartialApplyError{Applied: len(located), Total: len(hunks), Errors: failures}
	}
	return result, trailing, nil
}

// anchorLine 选较长的原文作为索引键，避免优先搜索空行或单个括号。
func anchorLine(pattern []string) int {
	idx := 0
	for i := range pattern {
		if len(pattern[i]) > len(pattern[idx]) {
			idx = i
		}
	}
	return idx
}

// locate 优先检查标准行号。偏移或无行号时，只有唯一匹配才能定位。
func locate(lines, old []string, h *Hunk, anchors map[string][]int) (int, error) {
	hint := h.OldStart - 1
	if len(old) == 0 {
		if h.Unnumbered && len(lines) > 0 {
			return 0, fmt.Errorf("insertion needs a context line or a numbered @@ header")
		}
		if h.OldStart < 0 || h.OldStart > len(lines) {
			return 0, fmt.Errorf("insertion position %d is outside the file", h.OldStart)
		}
		return h.OldStart, nil
	}
	for level, match := range []func([]string, []string, int) bool{matchAt, matchAtLoose, matchAtNormalized} {
		if h.Unnumbered && level > 0 {
			break
		}
		if !h.Unnumbered && match(lines, old, hint) {
			return hint, nil
		}
		found := -1
		offset := 0
		indexed := level == 0 && anchors != nil
		count := len(lines) - len(old) + 1
		var positions []int
		if indexed {
			offset = anchorLine(old)
			positions = anchors[old[offset]]
			count = len(positions)
		}
		for i := 0; i < count; i++ {
			pos := i
			if indexed {
				pos = positions[i] - offset
			}
			if match(lines, old, pos) {
				if found >= 0 {
					return 0, fmt.Errorf("ambiguous context at lines %d and %d; include more unchanged lines", found+1, pos+1)
				}
				found = pos
			}
		}
		if found >= 0 {
			return found, nil
		}
	}
	msg := fmt.Sprintf("context mismatch; reread the file and include current context. expected lines:\n%s", formatIndented(old[:min(len(old), 3)]))
	if hint >= 0 && hint < len(lines) {
		msg += fmt.Sprintf("\nactual lines at %d:\n%s", hint+1, formatIndented(lines[hint:hint+min(3, len(lines)-hint)]))
	}
	return 0, fmt.Errorf("%s", msg)
}

func extractOldLines(hunk *Hunk) []string {
	lines := make([]string, 0, len(hunk.Lines))
	for _, dl := range hunk.Lines {
		if dl.Kind != OpInsert {
			lines = append(lines, dl.Text)
		}
	}
	return lines
}

// formatIndented 格式化行列表用于错误信息展示（每行缩进显示）
func formatIndented(lines []string) string {
	var sb strings.Builder
	for i, line := range lines {
		if i > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString("            ")
		for offset := range line {
			if offset >= 160 {
				line = line[:offset] + "…"
				break
			}
		}
		sb.WriteString(line)
	}
	return sb.String()
}

// matchAt 检查 lines[pos:] 是否与 pattern 精确匹配
func matchAt(lines, pattern []string, pos int) bool {
	if pos < 0 || pos > len(lines)-len(pattern) {
		return false
	}
	for i, p := range pattern {
		if lines[pos+i] != p {
			return false
		}
	}
	return true
}

// matchAtLoose 检查 lines[pos:] 是否与 pattern 宽松匹配（忽略行尾空白）
// 用于处理 LLM 生成的 patch 中空白字符微小差异的情况
func matchAtLoose(lines, pattern []string, pos int) bool {
	if pos < 0 || pos > len(lines)-len(pattern) {
		return false
	}
	for i, p := range pattern {
		if strings.TrimRight(lines[pos+i], " \t") != strings.TrimRight(p, " \t") {
			return false
		}
	}
	return true
}

// matchAtNormalized 归一化匹配（忽略前导和尾部空白）
// 处理 LLM 缩进不一致的场景（如 tab/space 混用、缩进级别偏差）
func matchAtNormalized(lines, pattern []string, pos int) bool {
	if pos < 0 || pos > len(lines)-len(pattern) {
		return false
	}
	for i, p := range pattern {
		if strings.TrimSpace(lines[pos+i]) != strings.TrimSpace(p) {
			return false
		}
	}
	return true
}

// ApplyFileDiff 将单个文件 diff 应用到文本内容
func ApplyFileDiff(content string, fd *FileDiff) (string, error) {
	if fd == nil || len(fd.Hunks) == 0 {
		return content, nil
	}

	sep := "\n"
	crlf := strings.Count(content, "\r\n")
	mixed := crlf > 0 && crlf != strings.Count(content, "\n")
	if crlf > 0 && !mixed {
		sep = "\r\n"
		content = strings.ReplaceAll(content, "\r\n", "\n")
	}
	original := splitLines(content)
	lines := original
	if mixed {
		lines = slices.Clone(original)
		for i := range lines {
			lines[i] = strings.TrimSuffix(lines[i], "\r")
		}
	}
	trailing := strings.HasSuffix(content, "\n") || fd.OldName == "/dev/null"
	newLines, trailing, err := mergeHunks(lines, original, fd.Hunks, trailing, mixed)
	if err != nil {
		// 处理部分应用：返回部分修改后的内容 + 错误
		if pae, ok := err.(*PartialApplyError); ok {
			pae.File = fd.OldName
			for i := range pae.Errors {
				pae.Errors[i].File = fd.OldName
			}
		} else {
			if ae, ok := err.(*ApplyError); ok {
				ae.File = fd.OldName
			}
			return "", err
		}
	}
	result := strings.Join(newLines, sep)
	if trailing && len(newLines) > 0 {
		result += sep
	}
	return result, err
}

// FileAccessor 文件访问接口，用于多文件 patch 操作
type FileAccessor interface {
	ReadFile(path string) (string, error)
	WriteFile(path string, content string) error
	CreateFile(path string, content string) error
	DeleteFile(path string) error
}

// FileResult 单个文件的 patch 结果
type FileResult struct {
	Path    string // 文件路径
	Success bool   // 是否成功
	Error   string // 错误信息（如果失败）
}

// PatchResult 多文件 patch 的总结果
type PatchResult struct {
	Results    []FileResult // 每个文件的结果
	TotalFiles int          // 总文件数
	Succeeded  int          // 成功数
	Failed     int          // 失败数
}

// ApplyMultiFileDiff 将多文件 diff 应用到文件系统
func ApplyMultiFileDiff(mfd *MultiFileDiff, accessor FileAccessor) *PatchResult {
	if mfd == nil || len(mfd.Files) == 0 {
		return &PatchResult{}
	}

	pr := &PatchResult{
		TotalFiles: len(mfd.Files),
	}

	for _, fd := range mfd.Files {
		filePath := fd.NewName
		if filePath == "" || filePath == "/dev/null" {
			filePath = fd.OldName
		}

		err := applyToFile(&fd, filePath, accessor)
		result := FileResult{Path: filePath, Success: err == nil}
		if err != nil {
			result.Error = err.Error()
			pr.Failed++
		} else {
			pr.Succeeded++
		}
		pr.Results = append(pr.Results, result)
	}
	return pr
}

func applyToFile(fd *FileDiff, path string, fs FileAccessor) error {
	if fd.OldName != fd.NewName && fd.OldName != "/dev/null" && fd.NewName != "/dev/null" {
		return fmt.Errorf("renaming files is unsupported; use matching file paths")
	}
	if fd.OldName == "/dev/null" && fd.NewName == "/dev/null" {
		return fmt.Errorf("missing file path")
	}
	for i, h := range fd.Hunks {
		if !slices.ContainsFunc(h.Lines, func(l DiffLine) bool { return l.Kind != OpEqual }) {
			return fmt.Errorf("hunk #%d has no changes", i+1)
		}
	}
	if len(fd.Hunks) == 0 {
		return fmt.Errorf("no hunks for file")
	}
	var content string
	if fd.OldName != "/dev/null" {
		var err error
		content, err = fs.ReadFile(path)
		if err != nil {
			return fmt.Errorf("failed to read file: %w", err)
		}
	}
	if fd.NewName == "/dev/null" {
		// 删除要求完整原文精确匹配，避免宽松匹配移除已被修改的文件。
		lines := splitLines(strings.ReplaceAll(content, "\r\n", "\n"))
		offset := 0
		for _, h := range fd.Hunks {
			for _, dl := range h.Lines {
				if dl.Kind != OpDelete || offset >= len(lines) || lines[offset] != dl.Text || (dl.NoNewline && (offset != len(lines)-1 || strings.HasSuffix(content, "\n"))) {
					return fmt.Errorf("deletion must match the entire current file exactly")
				}
				offset++
			}
		}
		if offset != len(lines) {
			return fmt.Errorf("deletion does not cover the entire file")
		}
		return fs.DeleteFile(path)
	}
	next, err := ApplyFileDiff(content, fd)
	if err != nil {
		if partial, ok := err.(*PartialApplyError); ok {
			return fmt.Errorf("file unchanged: %w", &partial.Errors[0])
		}
		return err
	}
	if fd.OldName == "/dev/null" {
		return fs.CreateFile(path, next)
	}
	return fs.WriteFile(path, next)
}

// splitLines 将文本按行分割
func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	// 只移除末尾一个换行符（行终止符），保留空行
	text = strings.TrimSuffix(text, "\n")
	return strings.Split(text, "\n")
}

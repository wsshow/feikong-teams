package remote

import (
	"bytes"
	"context"
	"errors"
	"path"
	"unicode/utf8"

	"fkteams/internal/domain/event"
	d "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

// FindRequest 按起始目录、文件名模式和文本内容筛选有限的目录树。
type FindRequest struct {
	Workspace string `json:"workspace_id" jsonschema:"required"`
	Path      string `json:"path,omitempty" jsonschema:"description=起始相对目录，留空表示根"`
	Pattern   string `json:"pattern,omitempty" jsonschema:"description=文件名通配符，如 *.go"`
	Text      string `json:"text,omitempty" jsonschema:"description=在 UTF-8 文件中查找的原文"`
}

// FoundEntry 返回相对路径、文件属性和有限的匹配行号，Line 保留首个匹配行。
type FoundEntry struct {
	d.DirectoryEntry
	Path           string `json:"path"`
	Lines          []int  `json:"lines,omitempty"`
	LinesTruncated bool   `json:"lines_truncated,omitempty"`
	Line           int    `json:"line,omitempty"`
}

// FindResult 标出达到扫描预算或跳过不可读文件的情况。
type FindResult struct {
	Entries   []FoundEntry `json:"entries"`
	Truncated bool         `json:"truncated"`
	Skipped   int          `json:"skipped"`
}

// FindAgentFiles 在一次已授权的浏览器连接内搜索目录树，撤权时丢弃整个结果。
func (c *Catalog) FindAgentFiles(ctx context.Context, agent string, req FindRequest) (*FindResult, error) {
	target, chain, err := DirectAccess(ctx, agent)
	if err != nil || target != c {
		return nil, port.ErrDenied
	}
	if req.Pattern == "" {
		req.Pattern = "*"
	}
	_, err = path.Match(req.Pattern, "")
	if err != nil || len(req.Pattern) > 255 || len(req.Text) > 512 {
		return nil, ErrInvalidPath
	}
	return withWorkspaceAccess(c, ctx, chain, req.Workspace, event.ActionRemoteFind, req.Path == "" || validFileName(req.Path), true, nil, func(ctx context.Context, t d.ReadTarget, source port.FileReader) (*FindResult, error) {
		files, ok := source.(port.BrowserFiles)
		if !ok {
			return nil, ErrConnectFirst
		}
		return scanFiles(ctx, t, files, req)
	})
}

func scanFiles(ctx context.Context, target d.ReadTarget, files port.BrowserFiles, req FindRequest) (*FindResult, error) {
	result := &FindResult{Entries: []FoundEntry{}}
	dirs := []string{req.Path}
	pages, reads := 0, 0
	for i := 0; i < len(dirs); i++ {
		after := ""
		for {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if pages == 48 {
				result.Truncated = true
				return result, nil
			}
			pages++
			page, err := files.ListDirectory(ctx, target, dirs[i], after)
			if err != nil {
				if i == 0 {
					return nil, err
				}
				result.Skipped++
				break
			}
			for _, entry := range page.Entries {
				if entry.Name == "." || entry.Name == ".." || !validFileName(entry.Name) || path.Base(entry.Name) != entry.Name {
					return nil, errors.New("invalid directory response")
				}
				name := path.Join(dirs[i], entry.Name)
				if entry.Directory {
					if len(dirs) < 48 {
						dirs = append(dirs, name)
					} else {
						result.Truncated = true
					}
				}
				matches, _ := path.Match(req.Pattern, entry.Name)
				if !matches {
					continue
				}
				found := FoundEntry{DirectoryEntry: entry, Path: name}
				if req.Text != "" {
					if entry.Directory {
						continue
					}
					if entry.Size > 1<<20 {
						result.Skipped++
						continue
					}
					if reads == 32 {
						result.Truncated = true
						return result, nil
					}
					reads++
					data, err := files.ReadFile(ctx, target, name)
					if err != nil || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
						result.Skipped++
						continue
					}
					index := bytes.Index(data, []byte(req.Text))
					if index < 0 {
						continue
					}
					line := bytes.Count(data[:index], []byte("\n")) + 1
					found.Line = line
					for index >= 0 {
						if len(found.Lines) == 32 {
							found.LinesTruncated = true
							break
						}
						found.Lines = append(found.Lines, line)
						// 从下一行开始，跨行匹配也按起始行报告。
						newline := bytes.IndexByte(data[index:], '\n')
						if newline < 0 {
							break
						}
						data = data[index+newline+1:]
						index = bytes.Index(data, []byte(req.Text))
						if index >= 0 {
							line += 1 + bytes.Count(data[:index], []byte("\n"))
						}
					}
				}
				if len(result.Entries) == 100 {
					result.Truncated = true
					return result, nil
				}
				result.Entries = append(result.Entries, found)
			}
			if page.Next == "" {
				break
			}
			after = page.Next
		}
	}
	return result, nil
}

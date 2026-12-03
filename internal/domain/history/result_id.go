package history

import (
	"regexp"
	"strings"
)

var resultIDPattern = regexp.MustCompile(`^result_[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ValidResultID 判断标识是否为工具结果归档的规范 ID。
func ValidResultID(id string) bool { return resultIDPattern.MatchString(id) }

// ArchivedResultID 从本会话的旧版相对引用提取归档标识。
func (e TranscriptEvent) ArchivedResultID() string {
	ref := strings.ReplaceAll(e.ResultRef, `\`, "/")
	id := strings.TrimSuffix(strings.TrimPrefix(ref, "tool-results/"), ".json")
	if ref != "tool-results/"+id+".json" || !ValidResultID(id) {
		return ""
	}
	return id
}

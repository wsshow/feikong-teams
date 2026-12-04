package remote

import (
	"fkteams/internal/domain/event"
	"regexp"
)

// BuildJob 保存已登记的构建实例；远端状态由同一已认证主机上的 systemd 提供。
type BuildJob struct {
	ID        string `json:"job_id"`
	Workspace string `json:"workspace_id"`
	Profile   string `json:"profile"`
	Dispatch  string `json:"dispatch"`
	Created   int64  `json:"created"`
}

var buildProfile = regexp.MustCompile(`^[a-z][a-z0-9-]{0,47}$`)
var buildID = regexp.MustCompile(`^[A-Z2-7]{26,64}$`)
var journalCursor = regexp.MustCompile(`^[A-Za-z0-9=;:._+-]+$`)

// ValidBuildProfile 校验构建模板名的可配置部分。
func ValidBuildProfile(name string) bool { return buildProfile.MatchString(name) }

// BuildUnit 返回构建作业对应的 systemd 模板实例名称。
func BuildUnit(profile, id string) string { return "fkteams-build-" + profile + "@" + id + ".service" }

// BuildCommand 仅构造管理员部署的构建模板实例命令和当前作业的日志查询。
func BuildCommand(action, profile, id, cursor string) (ManagedCommand, bool) {
	const ctl = "systemctl --no-pager --no-ask-password "
	if action == event.ActionRemoteBuildProfiles {
		return ManagedCommand{line: ctl + "list-unit-files --type=service --no-legend 'fkteams-build-*@.service'"}, true
	}
	if !ValidBuildProfile(profile) || !buildID.MatchString(id) {
		return ManagedCommand{}, false
	}
	unit := BuildUnit(profile, id)
	var line string
	switch action {
	case event.ActionRemoteBuildStart:
		line = ctl + "--no-block start -- " + unit
	case event.ActionRemoteBuildCancel:
		line = ctl + "--no-block stop -- " + unit
	case event.ActionRemoteBuildGet:
		line = ctl + "show --property=LoadState,ActiveState,SubState,Result,ExecMainCode,ExecMainStatus,InvocationID,ExecMainStartTimestamp,ExecMainExitTimestamp -- " + unit
	case event.ActionRemoteBuildOutput:
		line = "journalctl --no-pager --quiet --output=short-iso --lines=+40 --show-cursor "
		if cursor != "" {
			if len(cursor) > 1024 || !journalCursor.MatchString(cursor) {
				return ManagedCommand{}, false
			}
			line += "--after-cursor='" + cursor + "' "
		}
		line += "_SYSTEMD_UNIT=" + unit
	default:
		return ManagedCommand{}, false
	}
	return ManagedCommand{line: line}, true
}

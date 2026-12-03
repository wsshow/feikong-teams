package event

// 远程资源操作用于持久审计，不携带文件内容和认证材料。
const (
	ActionRemoteIssueReadKey     = "remote_issue_read_key"
	ActionRemoteRevokeReadKey    = "remote_revoke_read_key"
	ActionRemoteGrantManager     = "remote_grant_manager"
	ActionRemoteRevokeManager    = "remote_revoke_manager"
	ActionRemoteGrantRead        = "remote_grant_read"
	ActionRemoteRevokeRead       = "remote_revoke_read"
	ActionRemoteGrantEdit        = "remote_grant_edit"
	ActionRemoteRevokeEdit       = "remote_revoke_edit"
	ActionRemoteJobPolicy        = "remote_job_policy"
	ActionRemoteSaveText         = "remote_save_text"
	ActionRemoteReadFile         = "remote_read_file"
	ActionRemoteCreateHost       = "remote_create_host"
	ActionRemoteDeleteHost       = "remote_delete_host"
	ActionRemoteCreateWorkspace  = "remote_create_workspace"
	ActionRemoteDeleteWorkspace  = "remote_delete_workspace"
	ActionRemoteCreateCredential = "remote_create_credential"
	ActionRemoteRotateCredential = "remote_rotate_credential"
	ActionRemoteRevokeCredential = "remote_revoke_credential"
	ActionRemoteSaveRoute        = "remote_save_route"
	ActionRemoteDeleteRoute      = "remote_delete_route"
	ActionRemoteSaveVault        = "remote_save_vault"
	ActionRemoteDeleteVault      = "remote_delete_vault"
	ActionRemoteProbeRoute       = "remote_probe_route"
	ActionRemoteBindProfile      = "remote_bind_profile"
)

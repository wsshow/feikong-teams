package remote

// CheckSpec 描述经用户选择的文件版本核验，超时以秒计。
type CheckSpec struct {
	Workspace string `json:"workspace"`
	Path      string `json:"path"`
	Version   string `json:"version"`
	Timeout   int    `json:"timeout"`
}

// JobState 表示持久作业的派发和终止状态。
type JobState string

const (
	Queued      JobState = "queued"
	Running     JobState = "running"
	Cancelling  JobState = "cancelling"
	Succeeded   JobState = "succeeded"
	Changed     JobState = "changed"
	Denied      JobState = "denied"
	Unconfirmed JobState = "unconfirmed"
	TimedOut    JobState = "timed_out"
	Cancelled   JobState = "cancelled"
	Interrupted JobState = "interrupted"
	Skipped     JobState = "skipped"
)

// Job 是一次有界核验的持久状态，不保存文件内容或认证材料。
type Job struct {
	ID    string `json:"id"`
	Owner string `json:"-"`
	CheckSpec
	Batch   string   `json:"batch,omitempty"`
	State   JobState `json:"state"`
	Updated int64    `json:"updated"`
}

// BatchStep 以同一批次内的先序下标引用前置核验。
type BatchStep struct {
	CheckSpec
	After []int `json:"after"`
}

// BatchSpec 保存整批核验及失败处理策略。
type BatchSpec struct {
	Steps         []BatchStep `json:"steps"`
	StopOnFailure bool        `json:"stop_on_failure"`
}

// JobEvent 是可重复读取的用户完成通知，每个作业最多一个终态事件。
type JobEvent struct {
	Sequence  int64    `json:"sequence"`
	Job       string   `json:"job"`
	State     JobState `json:"state"`
	Created   int64    `json:"created"`
	Workspace string   `json:"workspace"`
	Path      string   `json:"path"`
}

// JobPolicy 是实例级的作业并行上限和单用户待处理配额。
type JobPolicy struct {
	Parallel int   `json:"parallel"`
	Quota    int   `json:"quota"`
	Revision int64 `json:"revision"`
}

// JobTransition 是可按游标读取的作业状态记录，升级前的观测值标记为快照。
type JobTransition struct {
	Sequence int64    `json:"sequence"`
	At       int64    `json:"at"`
	State    JobState `json:"state"`
	Snapshot bool     `json:"snapshot,omitempty"`
}

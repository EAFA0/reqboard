package cache

// NewIssueCache 是 PRD 未要求的越界实现，用于演示 Orphan Diff 拦截。
func NewIssueCache(limit int) int {
	return limit * 2
}

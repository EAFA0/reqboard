package precheck

import "issue_service/internal/auth"

// PrecheckIssue 依赖 AuthService 权限结果；AuthService 方案未确认时走 mocked 链路。
func PrecheckIssue(issueID string) string {
	permission := auth.SyncAuthPermission(issueID)
	if permission == "" {
		return "denied"
	}
	return "precheck:" + issueID
}

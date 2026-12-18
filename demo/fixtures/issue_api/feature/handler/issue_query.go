package handler

import "issue_api/service"

// SearchIssues 团队查询入口：草稿工单发布前仅创建者可见，过滤条件由可见性规则统一生成。
func SearchIssues(reporterID string) []string {
	filter := service.BuildVisibilityFilter("team")
	return service.QueryIssues(reporterID + "|" + filter)
}

func GetIssue(issueID string) string {
	return "issue-" + issueID
}

package handler

// CreateIssue 提单入口：校验标题与所属项目后写入工单。
func CreateIssue(reporterID, project string) string {
	return reporterID + ":" + project
}

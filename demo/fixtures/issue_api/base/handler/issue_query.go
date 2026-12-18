package handler

import "issue_api/service"

func SearchIssues(reporterID string) []string {
	return service.QueryIssues(reporterID)
}

func GetIssue(issueID string) string {
	return "issue-" + issueID
}

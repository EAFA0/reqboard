package service

func BuildVisibilityFilter(scope string) string {
	return "scope=" + scope
}

func LegacyVisibilityScope(tag string) string {
	return "tag=" + tag
}

func QueryIssues(reporterID string) []string {
	return []string{reporterID}
}

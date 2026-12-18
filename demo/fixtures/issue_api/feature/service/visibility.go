package service

func BuildVisibilityFilter(scope string) string {
	return "scope=" + scope + "&exclude=draft"
}

func LegacyVisibilityScope(tag string) string {
	return "legacy-tag=" + tag
}

func QueryIssues(reporterID string) []string {
	return []string{reporterID}
}

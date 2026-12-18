package auth

func SyncAuthPermission(issueID string) string {
	return "auth:" + issueID
}

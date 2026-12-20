package agentopencode

import "testing"

func TestFormalOpenCodeLifecycleAgent(testingT *testing.T) {
	if capabilities().Permissions == nil || !capabilities().Permissions.ApprovalRequest {
		testingT.Fatal("OpenCode agent capabilities missing approval request")
	}
}

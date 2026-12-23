package store

import (
	"strings"
	"testing"
)

func TestIdleAgentsReadTheIdleIndexInOrder(t *testing.T) {
	plan := queryPlan(t, openTaskSchema(t), "idle_agent.sql", "ListIdleAgents")
	if !strings.Contains(plan, "INDEX account_idle") || strings.Contains(plan, "TEMP B-TREE") {
		t.Errorf("plan of ListIdleAgents:\n%s", plan)
	}
}

package store

import (
	"strings"
	"testing"
)

func TestAutoCloseReadsTheDoneIndexInOrder(t *testing.T) {
	plan := queryPlan(t, openTaskSchema(t), "auto_close.sql", "ListAutoCloseTickets")
	if !strings.Contains(plan, "INDEX ticket_done") || strings.Contains(plan, "TEMP B-TREE") {
		t.Errorf("plan of ListAutoCloseTickets:\n%s", plan)
	}
}

package store

import (
	"strings"
	"testing"
)

func TestActivityQueriesReadTheirIndexInOrder(t *testing.T) {
	pool := openTaskSchema(t)
	for name, index := range map[string]string{
		"ListBoardActivity":  "SEARCH v USING INDEX activity_board (board_id=? AND id<?)",
		"ListTicketActivity": "SEARCH v USING INDEX activity_ticket (ticket_id=? AND id<?)",
		"ListEpicActivity":   "SEARCH v USING INDEX activity_epic (epic_id=? AND rowid<?)",
	} {
		plan := queryPlan(t, pool, "activity.sql", name)
		if !strings.Contains(plan, index) || strings.Contains(plan, "TEMP B-TREE") {
			t.Errorf("%s does not read %q in order:\n%s", name, index, plan)
		}
	}
}

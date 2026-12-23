CREATE INDEX ticket_clearout ON ticket (clearout_id) WHERE clearout_id IS NOT NULL;

CREATE INDEX epic_clearout ON epic (clearout_id) WHERE clearout_id IS NOT NULL;

CREATE INDEX subtask_ticket ON subtask (ticket_id);

CREATE INDEX agent_session_ticket ON agent_session (ticket_id);

CREATE INDEX activity_epic ON activity (epic_id) WHERE epic_id IS NOT NULL;

CREATE INDEX ticket_description ON ticket (description_blob) WHERE description_blob IS NOT NULL;

CREATE INDEX comment_body ON comment (body_blob);

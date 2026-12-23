package output

import (
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

func (p *Printer) Claimed(c client.ClaimedTicket) error {
	return p.claimed("Claimed "+c.Ticket.ID, BranchLine(c.Ticket), c)
}

func (p *Printer) Reviewing(c client.ClaimedTicket) error {
	return p.claimed("Reviewing "+c.Ticket.ID, recordedBranchLine(c.Ticket), c)
}

func (p *Printer) claimed(heading, branch string, c client.ClaimedTicket) error {
	if c.Warnings == nil {
		c.Warnings = []string{}
	}
	facts := []string{line(heading), branch}
	if c.Ticket.AIAgent != nil {
		facts = append(facts, "Requested AI agent: "+line(c.Ticket.AIAgent.Name))
	}
	if c.Ticket.AIModel != nil {
		facts = append(facts, "Requested AI model: "+line(c.Ticket.AIModel.Name))
	}
	if c.Ticket.Attention {
		facts = append(facts, strings.TrimSuffix("Needs attention: "+line(c.Ticket.AttentionReason), ": "))
	}
	if c.Note != "" {
		facts = append(facts, "Note: "+line(c.Note))
	}
	facts = append(facts, contentBegin, indent+"Title: "+line(c.Ticket.Title), contentEnd)
	return p.result(strings.Join(facts, "\n")+"\n", c)
}

func BranchLine(t client.Ticket) string {
	if t.Branch == "" || t.Branch == t.BaseBranch {
		return "Branch: start your branch from " + line(t.BaseBranch)
	}
	return recordedBranchLine(t)
}

func recordedBranchLine(t client.Ticket) string {
	branch := t.Branch
	if branch == "" {
		branch = "not recorded"
	}
	return "Branch: " + line(branch) + " → base: " + line(t.BaseBranch)
}

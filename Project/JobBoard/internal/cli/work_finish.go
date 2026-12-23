package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/helper"
)

const (
	columnBacklog    = "backlog"
	columnReady      = "ready"
	columnInProgress = "in_progress"
	columnReview     = "review"
	columnDone       = "done"
	columnClosed     = "closed"
)

type heartbeatData struct {
	Ticket string `json:"ticket"`
	client.Heartbeat
}

func newReleaseCommand(a *app) *cobra.Command {
	var column string
	cmd := &cobra.Command{
		Use:   "release [<ticket>]",
		Short: "Give a claim back; without a ticket, the worktree's current claim",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			w, err := a.startWork(cmd.Context())
			if err != nil {
				return err
			}
			id, err := w.ticket(cmd.Context(), args)
			if err != nil {
				return err
			}
			got, err := w.api.ReleaseTicket(cmd.Context(), id, column)
			if err != nil {
				return err
			}
			return w.finished(cmd.Context(), got, fmt.Sprintf("Released %s to %s", got.Data.ID, got.Data.Column))
		},
	}
	cmd.Flags().StringVar(&column, "to", "", "column to move the ticket to: ready, backlog or done (default: ready)")
	return cmd
}

func newHeartbeatCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "heartbeat [<ticket>]",
		Short: "Send one heartbeat by hand; without a ticket, for the worktree's current claim",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			w, err := a.startWork(cmd.Context())
			if err != nil {
				return err
			}
			claim, err := w.current(strings.Join(args, ""))
			if err != nil {
				return err
			}
			if claim.SessionID == "" {
				return &client.Error{Code: contract.Conflict, Message: "the claim on " + claim.Ticket + " is a human's, which needs no heartbeat"}
			}
			got, err := w.api.SendHeartbeat(cmd.Context(), claim.SessionID)
			if err != nil {
				if endsClaim(err) {
					w.forget(cmd.Context(), claim.Ticket)
				}
				return err
			}
			stale := time.Duration(got.Data.StaleTimeoutMS) * time.Millisecond
			return a.out.As(got.ActedAs).Message(
				fmt.Sprintf("Heartbeat sent for %s; without another one the claim goes stale in %s", claim.Ticket, stale),
				heartbeatData{Ticket: claim.Ticket, Heartbeat: got.Data},
			)
		},
	}
}

func endsClaim(err error) bool {
	switch contract.CodeOf(err) {
	case contract.TakenOver, contract.Stale:
		return true
	case contract.NotFound:
		var refused *client.Error
		return errors.As(err, &refused) && refused.Details.EndReason != "" && refused.Details.EndReason != helper.EndAgentGone
	}
	return false
}

func newTakeoverCommand(a *app) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "takeover <ticket>",
		Short: "Take over the live claim of an agent (humans only)",
		Long: "Take over a ticket that an agent is working on. The command first shows who works on it and asks for\n" +
			"confirmation; --yes skips the question, not the warning.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			w, err := a.startWork(cmd.Context())
			if err != nil {
				return err
			}
			_, err = w.api.TakeOverTicket(cmd.Context(), args[0], false)
			var asked *client.Error
			if !errors.As(err, &asked) || asked.Code != contract.Conflict || asked.Details.Warning == "" {
				if err == nil {
					err = errors.New("the instance did not ask for confirmation; check the ticket")
				}
				return err
			}
			if err := a.confirm(cmd.InOrStdin(), asked, asked.Details.Warning, "not taken over", yes); err != nil {
				return err
			}
			got, err := w.api.TakeOverTicket(cmd.Context(), args[0], true)
			if err != nil {
				return err
			}
			w.remember(cmd.Context(), workClaim{Ticket: got.Data.ID, Account: got.ActedAs})
			return a.out.As(got.ActedAs).Message(takenOverText(got.Data, asked.Details.Holder), got.Data)
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "take over without asking")
	return stopAtRisk(cmd)
}

func (a *app) confirm(in io.Reader, asked *client.Error, question, refusal string, yes bool) error {
	if yes {
		a.out.Warning(question)
		return nil
	}
	refused := *asked
	if !a.interactive() {
		refused.Message = refusal + ": " + question + " Repeat the command with --yes to do so"
		return &refused
	}
	a.out.Ask(question)
	answer, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return nil
	}
	refused.Message = refusal + "; nothing changed"
	return &refused
}

func newReviewCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "review [<ticket>]",
		Short: "Hand claimed work over to Review; without a ticket, the worktree's current claim",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			w, err := a.startWork(cmd.Context())
			if err != nil {
				return err
			}
			id, err := w.ticket(cmd.Context(), args)
			if err != nil {
				return err
			}
			got, err := w.api.HandOverToReview(cmd.Context(), id)
			if err != nil {
				return err
			}
			return w.finished(cmd.Context(), got, "Handed "+got.Data.ID+" over to review")
		},
	}
}

func newApproveCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "approve <ticket>",
		Short: "Approve a ticket in Review",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			w, err := a.startWork(cmd.Context())
			if err != nil {
				return err
			}
			got, err := w.api.ApproveTicket(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			text := "Approved " + got.Data.ID + "; it is done"
			if got.Data.Column != columnDone {
				text = "Approved " + got.Data.ID + "; it waits in review for a human's approval"
			}
			return w.finished(cmd.Context(), got, text)
		},
	}
}

func newRequestChangesCommand(a *app) *cobra.Command {
	var comment string
	cmd := &cobra.Command{
		Use:   "request-changes <ticket>",
		Short: "Send a ticket in Review back to its author with a comment",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			w, err := a.startWork(cmd.Context())
			if err != nil {
				return err
			}
			got, err := w.api.RequestChanges(cmd.Context(), args[0], comment)
			if err != nil {
				return err
			}
			text := "Requested changes; " + got.Data.ID + " is back with its author"
			if got.Data.Column != columnInProgress {
				text = "Requested changes; " + got.Data.ID + " has no author to go back to and is in " + got.Data.Column
			}
			return w.finished(cmd.Context(), got, text)
		},
	}
	cmd.Flags().StringVarP(&comment, "message", "m", "", "comment that says what to change")
	_ = cmd.MarkFlagRequired("message")
	return cmd
}

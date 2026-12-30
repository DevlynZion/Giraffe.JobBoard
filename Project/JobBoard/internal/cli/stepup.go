package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
)

const runAgain = "; run the command again"

func untilInterrupted(parent context.Context) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
}

func withStepUp[T any](ctx context.Context, a *app, api *client.Client, call func(opts ...client.WriteOption) (T, error)) (T, error) {
	return withStepUpOr(ctx, a, api, "nothing changed", call)
}

func withStepUpOr[T any](ctx context.Context, a *app, api *client.Client, unchanged string, call func(opts ...client.WriteOption) (T, error)) (T, error) {
	var none T
	got, err := call()
	var asked *client.Error
	if !errors.As(err, &asked) || asked.Code != contract.StepUpRequired || asked.Details.StepUpID == "" || asked.Details.URL == "" {
		return got, err
	}
	if err := a.awaitStepUp(ctx, api, unchanged, asked); err != nil {
		return none, err
	}
	return call(client.WithStepUp(asked.Details.StepUpID))
}

func (a *app) awaitStepUp(parent context.Context, api *client.Client, unchanged string, asked *client.Error) error {
	ctx, stop := a.interrupts(parent)
	defer stop()
	link := asked.Details.URL
	a.out.Prompt("Confirm in your browser: " + sanitize.Line(link) + "\nWaiting until you approve or reject it there; Ctrl+C cancels.\n")
	if !onInstance(link, api.Address()) || a.openBrowser(link) != nil {
		a.out.Notice("the browser was not opened; open the link yourself")
	}
	refused := func(code contract.Code, reason string) error {
		return &client.Error{Code: code, Message: unchanged + ": " + reason, Details: asked.Details}
	}
	for {
		got, err := api.StepUp(ctx, asked.Details.StepUpID)
		switch {
		case err != nil && ctx.Err() != nil:
			return refused(contract.StepUpRequired, "cancelled before the action was confirmed")
		case err != nil:
			return err
		}
		switch got.Status {
		case client.StepUpPending:
		case client.StepUpApproved:
			return nil
		case client.StepUpRejected:
			return refused(contract.Forbidden, "it was rejected in the browser")
		case client.StepUpExpired:
			return refused(contract.StepUpRequired, "the confirmation expired before it was approved"+runAgain)
		case client.StepUpUsed:
			return refused(contract.StepUpRequired, "the confirmation was already used"+runAgain)
		default:
			return fmt.Errorf("%s: the instance answered with the unknown status %q", unchanged, got.Status)
		}
	}
}

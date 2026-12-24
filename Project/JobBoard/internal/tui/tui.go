package tui

import (
	"context"
	"crypto/rand"
	"errors"
	"math/big"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

type API interface {
	Board(ctx context.Context, key string) (client.Board, error)
	Tickets(ctx context.Context, board string, filter client.TicketFilter, page client.PageOptions) (client.Page[client.ListedTicket], error)
	Ticket(ctx context.Context, id string) (client.Ticket, error)
	Comments(ctx context.Context, id string, page client.PageOptions) (client.Page[client.Comment], error)
	History(ctx context.Context, id string, page client.PageOptions) (client.Page[client.HistoryEntry], error)
	Events(ctx context.Context, board, lastEventID string) (Stream, error)
}

type Stream interface {
	Next() (client.BoardEvent, error)
	Close()
}

type Options struct {
	API      API
	Board    client.Board
	Instance string
	ASCII    bool
}

type instanceAPI struct {
	*client.Client
}

func Connected(c *client.Client) API {
	return instanceAPI{c}
}

func (a instanceAPI) Events(ctx context.Context, board, lastEventID string) (Stream, error) {
	stream, err := a.Client.Events(ctx, board, lastEventID)
	if err != nil {
		return nil, err
	}
	return stream, nil
}

func Run(ctx context.Context, opts Options) error {
	return run(ctx, opts)
}

func run(parent context.Context, opts Options, program ...tea.ProgramOption) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	_, err := tea.NewProgram(newModel(ctx, opts), append(program, tea.WithContext(ctx))...).Run()
	if errors.Is(err, tea.ErrInterrupted) || parent.Err() != nil {
		return nil
	}
	return err
}

func sendAfter(delay time.Duration, msg tea.Msg) tea.Cmd {
	return tea.Tick(delay, func(time.Time) tea.Msg { return msg })
}

func randomUpTo(limit time.Duration) time.Duration {
	n, err := rand.Int(rand.Reader, big.NewInt(int64(limit)+1))
	if err != nil {
		return limit
	}
	return time.Duration(n.Int64())
}

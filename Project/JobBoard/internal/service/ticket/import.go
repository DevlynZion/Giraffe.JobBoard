package ticket

import (
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

type Import struct {
	Title                 string
	Description           string
	Labels                []string
	IssueURL              string
	ConfirmPossibleSecret bool
}

func (s *Service) CreateImported(w *write.W, p auth.Principal, boardKey string, mark int64, item Import) error {
	in, err := createInput(Fields{Title: item.Title, Description: item.Description, ConfirmPossibleSecret: item.ConfirmPossibleSecret})
	if err != nil {
		return err
	}
	if err := checkLink(LinkIssue, item.IssueURL); err != nil {
		return err
	}
	texts := make([]fieldText, len(item.Labels))
	for i, name := range item.Labels {
		if err := validate.NewLabelName(name); err != nil {
			return err
		}
		texts[i] = fieldText{"label", name}
	}
	if err := checkSecretTexts(item.ConfirmPossibleSecret, texts...); err != nil {
		return err
	}
	ctx, q := w.Context(), w.Queries()
	b, err := memberBoard(ctx, q, p.AccountID, boardKey)
	if err != nil {
		return err
	}
	priority, err := checkCreate(ctx, q, p, b, in)
	if err != nil {
		return err
	}
	if b.nextTicketNumber > mark {
		return errNumberMoved
	}
	if _, err := insert(w, b, in, priority, boardEpic{}); err != nil {
		return err
	}
	e, err := openLinked(w, p, b.key, b.nextTicketNumber)
	if err != nil {
		return err
	}
	for _, name := range item.Labels {
		if err := e.addLabel(name, true); err != nil {
			return err
		}
	}
	_, err = e.addLink(nil, NewLink{Kind: LinkIssue, Value: item.IssueURL, ConfirmPossibleSecret: true})
	return err
}

package web

import (
	"errors"
	"net/http"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/board"
)

var errBoardsNotConfigured = errors.New("web: the board service is not configured")

func init() {
	register(func(s *Site, r *api.Router) {
		s.handle(r, http.MethodGet, "/{$}", s.home)
		s.handle(r, http.MethodGet, "/fragments/boards", s.boardList)
	})
}

func (s *Site) home(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	boards, err := s.boards(r, p)
	if err != nil {
		return err
	}
	return s.render(w, r, p, "home", view{Title: "Boards", Data: boards})
}

func (s *Site) boardList(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	boards, err := s.boards(r, p)
	if err != nil {
		return err
	}
	return s.fragment(w, "home", "board_list", boards)
}

func (s *Site) boards(r *http.Request, p auth.Principal) ([]board.Board, error) {
	if s.deps.Boards == nil {
		return nil, errBoardsNotConfigured
	}
	return s.deps.Boards.List(r.Context(), p.AccountID, false)
}

package ticket

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

const (
	DefaultPageLimit = 50
	MaxPageLimit     = 200
)

const (
	FieldLimit  = "limit"
	FieldCursor = "cursor"
)

var (
	errPageLimit  = errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldLimit, Reason: fmt.Sprintf("must be a whole number from 1 to %d", MaxPageLimit)})
	errPageCursor = errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldCursor, Reason: "is not a cursor returned by this list"})
)

type Page struct {
	Limit  int
	Cursor string
}

type pageKey struct {
	at int64
	id int64
}

func (p Page) RowLimit() (int, error) {
	if p.Limit == 0 {
		return DefaultPageLimit, nil
	}
	if p.Limit < 1 || p.Limit > MaxPageLimit {
		return 0, errPageLimit
	}
	return p.Limit, nil
}

func (p Page) after(first pageKey) (pageKey, error) {
	if p.Cursor == "" {
		return first, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(p.Cursor)
	if err != nil {
		return pageKey{}, errPageCursor
	}
	at, id, ok := strings.Cut(string(raw), ".")
	if !ok {
		return pageKey{}, errPageCursor
	}
	var k pageKey
	if k.at, err = strconv.ParseInt(at, 10, 64); err != nil || k.at < 1 {
		return pageKey{}, errPageCursor
	}
	if k.id, err = strconv.ParseInt(id, 10, 64); err != nil || k.id < 1 {
		return pageKey{}, errPageCursor
	}
	return k, nil
}

func (k pageKey) cursor() string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(k.at, 10) + "." + strconv.FormatInt(k.id, 10)))
}

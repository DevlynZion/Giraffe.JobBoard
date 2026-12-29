package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
)

const MaxRequestBody = 1 << 20

type dataEnvelope struct {
	Data    any    `json:"data"`
	ActedAs string `json:"acted_as,omitempty"`
}

type pageEnvelope struct {
	Data       any    `json:"data"`
	NextCursor string `json:"next_cursor,omitempty"`
}

type errorBody struct {
	Code    contract.Code `json:"code"`
	Message string        `json:"message"`
	Details errorDetails  `json:"details"`
}

type errorDetails struct {
	Holder            string  `json:"holder,omitempty"`
	Since             string  `json:"since,omitempty"`
	Blockers          []int64 `json:"blockers,omitempty"`
	RetryAfterSeconds int64   `json:"retry_after_seconds,omitempty"`
	RetryAfterMS      int64   `json:"retry_after_ms,omitempty"`
	Field             string  `json:"field,omitempty"`
	Reason            string  `json:"reason,omitempty"`
	Warning           string  `json:"warning,omitempty"`
	StepUpID          string  `json:"step_up_id,omitempty"`
	URL               string  `json:"url,omitempty"`
	Revision          int64   `json:"revision,omitempty"`
	EndReason         string  `json:"end_reason,omitempty"`
	FallbackIntervalS int64   `json:"fallback_interval_s,omitempty"`
}

type errorEnvelope struct {
	Error errorBody `json:"error"`
}

func WriteData(w http.ResponseWriter, status int, data any) {
	writeJSON(w, status, dataEnvelope{Data: data})
}

func WriteActed(w http.ResponseWriter, status int, data any, actedAs string) {
	writeJSON(w, status, dataEnvelope{Data: data, ActedAs: actedAs})
}

func WriteError(w http.ResponseWriter, r *http.Request, err error) {
	code, message := PublicError(r, err)
	body := errorBody{Code: code, Message: message}
	if d, ok := errs.DetailsOf(err); ok {
		body.Details = errorDetails{
			Holder:    d.Holder,
			Since:     optionalTimestamp(d.Since),
			Blockers:  d.Blockers,
			Field:     d.Field,
			Reason:    d.Reason,
			Warning:   d.Warning,
			StepUpID:  d.StepUpID,
			URL:       d.URL,
			Revision:  d.Revision,
			EndReason: d.EndReason,

			FallbackIntervalS: int64(d.FallbackInterval / time.Second),
		}
		if d.RetryAfter > 0 {
			body.Details.RetryAfterSeconds = retryAfterSeconds(d.RetryAfter)
			body.Details.RetryAfterMS = int64((d.RetryAfter + time.Millisecond - 1) / time.Millisecond)
		}
	}
	SetRetryAfter(w, err)
	writeJSON(w, code.HTTPStatus(), errorEnvelope{Error: body})
}

func PublicError(r *http.Request, err error) (contract.Code, string) {
	code := contract.CodeOf(err)
	if code != contract.Internal {
		return code, err.Error()
	}
	loggerFrom(r).ErrorContext(r.Context(), "request failed", slog.String("method", r.Method), slog.String("path", r.URL.Path), slog.Any("error", err))
	return code, errs.ErrInternal.Error()
}

func SetRetryAfter(w http.ResponseWriter, err error) {
	if d, ok := errs.DetailsOf(err); ok && d.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.FormatInt(retryAfterSeconds(d.RetryAfter), 10))
	}
}

func retryAfterSeconds(d time.Duration) int64 {
	return int64(math.Ceil(d.Seconds()))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	payload, err := json.Marshal(v)
	if err != nil {
		status = http.StatusInternalServerError
		payload, _ = json.Marshal(errorEnvelope{Error: errorBody{Code: contract.Internal, Message: errs.ErrInternal.Error()}})
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write(append(payload, '\n'))
}

func DecodeJSON(r *http.Request, v any) error {
	if r.Body == nil {
		return errs.With(errs.ErrInvalidInput, errs.Details{Reason: "request body is empty"})
	}
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(v); err != nil {
		return decodeError(err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		if err == nil {
			return errs.With(errs.ErrInvalidInput, errs.Details{Reason: "request body holds more than one JSON value"})
		}
		return decodeError(err)
	}
	return nil
}

func decodeError(err error) error {
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		return tooLarge()
	}
	if errors.Is(err, io.EOF) {
		return errs.With(errs.ErrInvalidInput, errs.Details{Reason: "request body is empty"})
	}
	return errs.With(errs.ErrInvalidInput, errs.Details{Reason: "request body is not valid JSON"})
}

func tooLarge() error {
	return errs.With(errs.ErrTooLarge, errs.Details{Reason: fmt.Sprintf("request body exceeds %d bytes", MaxRequestBody)})
}

func readBody(r *http.Request) ([]byte, error) {
	if r.Body == nil {
		return nil, nil
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, decodeError(err)
	}
	return raw, nil
}

func decodeBody(r *http.Request, v any) ([]byte, error) {
	raw, err := peekBody(r)
	if err != nil {
		return nil, err
	}
	return raw, DecodeJSON(r, v)
}

func peekBody(r *http.Request) ([]byte, error) {
	raw, err := readBody(r)
	if err != nil {
		return nil, err
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	return raw, nil
}

func pageQuery(r *http.Request) (ticket.Page, error) {
	query := r.URL.Query()
	page := ticket.Page{Cursor: query.Get(ticket.FieldCursor)}
	raw := query.Get(ticket.FieldLimit)
	if raw == "" {
		return page, nil
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 || limit > ticket.MaxPageLimit {
		return ticket.Page{}, errs.With(errs.ErrInvalidInput, errs.Details{Field: ticket.FieldLimit, Reason: "must be a whole number from 1 to " + strconv.Itoa(ticket.MaxPageLimit)})
	}
	page.Limit = limit
	return page, nil
}

package api

import (
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/metrics"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	instancesvc "github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/instance"
)

const MaxIdempotencyKeyLength = 128

type Handler struct {
	mux     *http.ServeMux
	logger  *slog.Logger
	routes  []Route
	doc     map[string]any
	authn   Authenticator
	limit   *RateLimiter
	upkeep  *instancesvc.Maintenance
	counts  *metrics.Registry
	classes map[string]metrics.Class
}

func NewHandler(logger *slog.Logger, deps Deps, extra ...func(*Router)) (*Handler, error) {
	return buildHandler(logger, deps, openapiFragments(), append(registered(), extra...))
}

func openapiFragments() fs.FS {
	sub, err := fs.Sub(openapiFS, "openapi")
	if err != nil {
		panic(err)
	}
	return sub
}

func buildHandler(logger *slog.Logger, deps Deps, fragments fs.FS, registrations []func(*Router)) (*Handler, error) {
	if logger == nil {
		logger = slog.New(NewRedactingHandler(slog.Default().Handler()))
	}
	doc, err := loadOpenAPI(fragments)
	if err != nil {
		return nil, err
	}
	serveDoc, err := openapiHandler(doc)
	if err != nil {
		return nil, err
	}
	router := &Router{deps: deps}
	router.PublicGet(APIPrefix+"/openapi.json", serveDoc)
	for _, reg := range registrations {
		reg(router)
	}
	if router.err != nil {
		return nil, router.err
	}
	h := &Handler{logger: logger, routes: router.Routes(), doc: doc, upkeep: deps.Maintenance, counts: deps.Metrics.Registry(), classes: map[string]metrics.Class{}}
	mux := http.NewServeMux()
	for _, rt := range router.routes {
		pattern := rt.Method + " " + rt.Pattern
		h.classes[pattern] = rt.class()
		mux.Handle(pattern, h.wrapRoute(rt))
	}
	mux.HandleFunc(APIPrefix+"/", func(w http.ResponseWriter, r *http.Request) {
		WriteError(w, r, errs.With(errs.ErrNotFound, errs.Details{Reason: "no such endpoint"}))
	})
	h.mux = mux
	return h, nil
}

func (h *Handler) Routes() []Route {
	out := make([]Route, len(h.routes))
	copy(out, h.routes)
	return out
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rec := &statusRecorder{ResponseWriter: w}
	r = r.WithContext(withLogger(r.Context(), h.logger))
	defer func() {
		if p := recover(); p != nil {
			if p == http.ErrAbortHandler {
				panic(p)
			}
			h.logger.ErrorContext(r.Context(), "handler panic", slog.String("method", r.Method), slog.String("path", r.URL.Path), slog.Any("panic", p))
			if !rec.wroteHeader {
				WriteError(rec, r, errs.ErrInternal)
			}
		}
		h.counts.Request(h.classOf(r), rec.status())
		h.logger.InfoContext(r.Context(), "request",
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			slog.Int("status", rec.status()),
			slog.Int64("bytes", rec.bytes),
			slog.Duration("duration", time.Since(start)),
			slog.String("remote", r.RemoteAddr),
			slog.String("client_version", r.Header.Get(HeaderClientVersion)),
		)
	}()
	rec.Header().Set(HeaderMinClientVersion, MinClientVersion)
	rec.Header().Set(HeaderRecommendedClientVersion, RecommendedClientVersion)
	if r.ContentLength > MaxRequestBody {
		WriteError(rec, r, tooLarge())
		return
	}
	if r.Body != nil {
		r.Body = http.MaxBytesReader(rec, r.Body, MaxRequestBody)
	}
	h.mux.ServeHTTP(rec, r)
}

func (h *Handler) classOf(r *http.Request) metrics.Class {
	if class, ok := h.classes[r.Pattern]; ok {
		return class
	}
	return metrics.ClassOther
}

func (h *Handler) wrapRoute(rt Route) http.Handler {
	next := rt.Handler
	fail := rt.fail()
	write := rt.IsWrite()
	needsAuth := rt.NeedsAuth()
	refusedInMaintenance := write && h.upkeep != nil && !allowedInMaintenance(rt)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if needsAuth || rt.LoopbackOpen && !fromLoopback(r) {
			authed, err := h.authenticateAndLimit(r)
			switch {
			case err == nil:
				r = authed
			case !rt.Anonymous || presentsCredential(r):
				fail(w, r, err)
				return
			}
		}
		if refusedInMaintenance {
			if err := h.upkeep.CheckWritable(r.Context()); err != nil {
				fail(w, r, err)
				return
			}
		}
		if write {
			if err := checkWrite(r); err != nil {
				fail(w, r, err)
				return
			}
		}
		if rt.NoDeadline || rt.WriteTimeout > 0 {
			var deadline time.Time
			if !rt.NoDeadline {
				deadline = time.Now().Add(rt.WriteTimeout)
			}
			rc := http.NewResponseController(w)
			_ = rc.SetReadDeadline(deadline)
			_ = rc.SetWriteDeadline(deadline)
		}
		next.ServeHTTP(w, r)
	})
}

func checkWrite(r *http.Request) error {
	if clientTooOld(r.Header.Get(HeaderClientVersion)) {
		return errs.With(errs.ErrClientTooOld, errs.Details{Reason: "upgrade the client to " + MinClientVersion + " or later"})
	}
	_, err := idempotencyKey(r)
	return err
}

func IdempotencyKey(r *http.Request) string {
	key, _ := idempotencyKey(r)
	return key
}

func idempotencyKey(r *http.Request) (string, error) {
	key := strings.TrimSpace(r.Header.Get(HeaderIdempotencyKey))
	if key == "" {
		return "", errs.With(errs.ErrInvalidInput, errs.Details{Field: HeaderIdempotencyKey, Reason: "writes need an Idempotency-Key header"})
	}
	if len(key) > MaxIdempotencyKeyLength {
		return "", errs.With(errs.ErrInvalidInput, errs.Details{Field: HeaderIdempotencyKey, Reason: "the key is longer than 128 bytes"})
	}
	for _, c := range []byte(key) {
		if c < 0x21 || c > 0x7e {
			return "", errs.With(errs.ErrInvalidInput, errs.Details{Field: HeaderIdempotencyKey, Reason: "the key must be printable ASCII without spaces"})
		}
	}
	return key, nil
}

type statusRecorder struct {
	http.ResponseWriter
	code        int
	bytes       int64
	wroteHeader bool
}

func (s *statusRecorder) WriteHeader(code int) {
	if !s.wroteHeader {
		s.code = code
		s.wroteHeader = true
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if !s.wroteHeader {
		s.WriteHeader(http.StatusOK)
	}
	n, err := s.ResponseWriter.Write(b)
	s.bytes += int64(n)
	return n, err
}

func (s *statusRecorder) Unwrap() http.ResponseWriter {
	return s.ResponseWriter
}

func (s *statusRecorder) status() int {
	if !s.wroteHeader {
		return http.StatusOK
	}
	return s.code
}

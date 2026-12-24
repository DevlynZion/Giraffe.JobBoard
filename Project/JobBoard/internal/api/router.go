package api

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/metrics"
)

const APIPrefix = "/api/v1"

const (
	LongPollWait         = 90 * time.Second
	LongPollWriteTimeout = LongPollWait + 30*time.Second
)

type Route struct {
	Method       string
	Pattern      string
	Handler      http.Handler
	WriteTimeout time.Duration
	NoDeadline   bool
	Public       bool
	Anonymous    bool
	LoopbackOpen bool
	Protected    bool
	Fail         func(http.ResponseWriter, *http.Request, error)
}

func (rt Route) NeedsAuth() bool {
	return !rt.Public && (rt.Protected || strings.HasPrefix(rt.Pattern, APIPrefix+"/"))
}

func (rt Route) fail() func(http.ResponseWriter, *http.Request, error) {
	if rt.Fail != nil {
		return rt.Fail
	}
	return WriteError
}

func (rt Route) class() metrics.Class {
	switch {
	case rt.NoDeadline:
		return metrics.ClassEventStream
	case rt.WriteTimeout == LongPollWriteTimeout:
		return metrics.ClassLongPoll
	case rt.IsWrite():
		return metrics.ClassWrite
	}
	return metrics.ClassRead
}

func (rt Route) IsWrite() bool {
	return isWriteMethod(rt.Method)
}

func isWriteMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	}
	return false
}

type Router struct {
	routes []Route
	err    error
	deps   Deps
}

func (r *Router) Deps() Deps {
	return r.deps
}

func (r *Router) Handle(rt Route) {
	if r.err != nil {
		return
	}
	if rt.Method == "" || rt.Pattern == "" || rt.Handler == nil {
		r.err = fmt.Errorf("route %q %q: method, pattern and handler are required", rt.Method, rt.Pattern)
		return
	}
	for _, existing := range r.routes {
		if existing.Method == rt.Method && existing.Pattern == rt.Pattern {
			r.err = fmt.Errorf("route %s %s registered twice", rt.Method, rt.Pattern)
			return
		}
	}
	r.routes = append(r.routes, rt)
}

func (r *Router) Get(pattern string, h http.HandlerFunc) {
	r.Handle(Route{Method: http.MethodGet, Pattern: pattern, Handler: h})
}

func (r *Router) PublicGet(pattern string, h http.HandlerFunc) {
	r.Handle(Route{Method: http.MethodGet, Pattern: pattern, Handler: h, Public: true})
}

func (r *Router) AnonymousGet(pattern string, h http.HandlerFunc) {
	r.Handle(Route{Method: http.MethodGet, Pattern: pattern, Handler: h, Anonymous: true})
}

func (r *Router) Post(pattern string, h http.HandlerFunc) {
	r.Handle(Route{Method: http.MethodPost, Pattern: pattern, Handler: h})
}

func (r *Router) PublicPost(pattern string, h http.HandlerFunc) {
	r.Handle(Route{Method: http.MethodPost, Pattern: pattern, Handler: h, Public: true})
}

func (r *Router) Put(pattern string, h http.HandlerFunc) {
	r.Handle(Route{Method: http.MethodPut, Pattern: pattern, Handler: h})
}

func (r *Router) Patch(pattern string, h http.HandlerFunc) {
	r.Handle(Route{Method: http.MethodPatch, Pattern: pattern, Handler: h})
}

func (r *Router) Delete(pattern string, h http.HandlerFunc) {
	r.Handle(Route{Method: http.MethodDelete, Pattern: pattern, Handler: h})
}

func (r *Router) LongPoll(method, pattern string, h http.HandlerFunc) {
	r.Handle(Route{Method: method, Pattern: pattern, Handler: h, WriteTimeout: LongPollWriteTimeout})
}

func (r *Router) EventStream(pattern string, h http.HandlerFunc) {
	r.Handle(Route{Method: http.MethodGet, Pattern: pattern, Handler: h, NoDeadline: true})
}

func (r *Router) Routes() []Route {
	out := make([]Route, len(r.routes))
	copy(out, r.routes)
	return out
}

var (
	registryMu sync.Mutex
	registry   []func(*Router)
)

func Register(fn func(*Router)) {
	registryMu.Lock()
	defer registryMu.Unlock()
	registry = append(registry, fn)
}

func registered() []func(*Router) {
	registryMu.Lock()
	defer registryMu.Unlock()
	out := make([]func(*Router), len(registry))
	copy(out, registry)
	return out
}

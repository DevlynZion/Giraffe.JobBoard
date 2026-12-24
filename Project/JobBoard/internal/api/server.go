package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

var ErrNetworkListen = errors.New("network listening needs the Team profile, which is on hold")

type Timeouts struct {
	ReadHeader time.Duration
	Read       time.Duration
	Write      time.Duration
	Idle       time.Duration
}

var DefaultTimeouts = Timeouts{
	ReadHeader: 10 * time.Second,
	Read:       30 * time.Second,
	Write:      30 * time.Second,
	Idle:       10 * time.Minute,
}

const MaxHeaderBytes = 64 << 10

type Options struct {
	Host          string
	Port          int
	Logger        *slog.Logger
	Timeouts      Timeouts
	Authenticator Authenticator
	RateLimiter   *RateLimiter
	Deps          Deps
	Routes        []func(*Router)
}

type Server struct {
	http      *http.Server
	listeners []net.Listener
}

func New(opts Options) (*Server, error) {
	h, err := NewHandler(opts.Logger, opts.Deps, opts.Routes...)
	if err != nil {
		return nil, err
	}
	h.authn = opts.Authenticator
	h.limit = opts.RateLimiter
	if h.limit == nil {
		h.limit = NewRateLimiter(SoloRateLimits())
	}
	return newServer(opts, h)
}

func newServer(opts Options, h http.Handler) (*Server, error) {
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(NewRedactingHandler(slog.Default().Handler()))
	}
	hosts, err := LoopbackHosts(opts.Host)
	if err != nil {
		return nil, err
	}
	listeners, err := listenLoopback(hosts, opts.Port, logger)
	if err != nil {
		return nil, err
	}
	t := opts.Timeouts
	if t == (Timeouts{}) {
		t = DefaultTimeouts
	}
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: t.ReadHeader,
		ReadTimeout:       t.Read,
		WriteTimeout:      t.Write,
		IdleTimeout:       t.Idle,
		MaxHeaderBytes:    MaxHeaderBytes,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}
	return &Server{http: srv, listeners: listeners}, nil
}

func LoopbackHosts(host string) ([]string, error) {
	h := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(host), "["), "]")
	if h == "" || strings.EqualFold(h, "localhost") {
		return []string{"127.0.0.1", "::1"}, nil
	}
	if i := strings.IndexByte(h, '%'); i >= 0 {
		return nil, fmt.Errorf("listen on %s: %w", host, ErrNetworkListen)
	}
	ip := net.ParseIP(h)
	if ip == nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("listen on %s: %w", host, ErrNetworkListen)
	}
	return []string{ip.String()}, nil
}

func listenLoopback(hosts []string, port int, logger *slog.Logger) ([]net.Listener, error) {
	if port < 0 || port > 65535 {
		return nil, fmt.Errorf("listen: port %d is out of range", port)
	}
	var listeners []net.Listener
	for i, host := range hosts {
		l, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
		if err != nil {
			if i > 0 {
				logger.Warn("loopback listener not started", slog.String("host", host), slog.Any("error", err))
				continue
			}
			for _, open := range listeners {
				_ = open.Close()
			}
			return nil, fmt.Errorf("listen on %s: %w", host, err)
		}
		listeners = append(listeners, l)
		if port == 0 {
			port = l.Addr().(*net.TCPAddr).Port
		}
	}
	return listeners, nil
}

func (s *Server) Addrs() []net.Addr {
	out := make([]net.Addr, len(s.listeners))
	for i, l := range s.listeners {
		out[i] = l.Addr()
	}
	return out
}

func (s *Server) Port() int {
	return s.listeners[0].Addr().(*net.TCPAddr).Port
}

func (s *Server) Serve() error {
	errc := make(chan error, len(s.listeners))
	var wg sync.WaitGroup
	for _, l := range s.listeners {
		wg.Add(1)
		go func(l net.Listener) {
			defer wg.Done()
			errc <- s.http.Serve(l)
		}(l)
	}
	err := <-errc
	if !errors.Is(err, http.ErrServerClosed) {
		_ = s.http.Close()
	}
	wg.Wait()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (s *Server) Shutdown(ctx context.Context) error {
	err := s.http.Shutdown(ctx)
	s.closeListeners()
	return err
}

func (s *Server) Close() error {
	err := s.http.Close()
	s.closeListeners()
	return err
}

func (s *Server) closeListeners() {
	for _, l := range s.listeners {
		_ = l.Close()
	}
}

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey/passkeytest"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

const (
	adminName      = "load-admin"
	boardLetters   = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	maxBoards      = len(boardLetters)
	requestTimeout = 30 * time.Second
)

var (
	errNotLoopback = errors.New("-address must be an http address on a loopback IP")
	errNoCode      = errors.New("the data folder has no unused bootstrap code: a load test needs a new instance")
)

type options struct {
	DataDir        string
	Address        string
	Out            string
	Boards         int
	AgentsPerBoard int
	Settings       []string
}

type preparedBoard struct {
	Key        string `json:"key"`
	Credential string `json:"credential"`
}

type prepared struct {
	Boards []preparedBoard `json:"boards"`
}

type answer struct {
	Data  json.RawMessage `json:"data"`
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Details struct {
			StepUpID string `json:"step_up_id"`
		} `json:"details"`
	} `json:"error"`
}

type admin struct {
	address   string
	http      *http.Client
	store     *store.Store
	stepUps   *stepup.Service
	cookie    *http.Cookie
	csrf      string
	sessionID int64
	requests  int
}

func main() {
	opts, err := parse(os.Args[1:], os.Stderr)
	if err == nil {
		err = run(context.Background(), opts)
	}
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "prepare:", err)
		os.Exit(1)
	}
}

func parse(args []string, stderr io.Writer) (options, error) {
	var o options
	fs := flag.NewFlagSet("prepare", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&o.DataDir, "data-dir", "", "data folder of the running load test instance")
	fs.StringVar(&o.Address, "address", "", "address of the instance, e.g. http://127.0.0.1:50000")
	fs.StringVar(&o.Out, "out", "", "file for the board keys and enrollment credentials")
	fs.IntVar(&o.Boards, "boards", 1, "number of boards")
	fs.IntVar(&o.AgentsPerBoard, "agents-per-board", 1, "uses of each board's enrollment credential")
	fs.Func("setting", "instance setting as key=value; may be repeated", func(v string) error {
		if key, value, ok := strings.Cut(v, "="); !ok || key == "" || !json.Valid([]byte(value)) {
			return errors.New("must be key=value with a JSON value")
		}
		o.Settings = append(o.Settings, v)
		return nil
	})
	if err := fs.Parse(args); err != nil {
		return options{}, err
	}
	if o.DataDir == "" || o.Out == "" {
		return options{}, errors.New("-data-dir and -out are required")
	}
	if o.Boards < 1 || o.Boards > maxBoards || o.AgentsPerBoard < 1 {
		return options{}, fmt.Errorf("-boards must be 1 to %d and -agents-per-board at least 1", maxBoards)
	}
	u, err := url.Parse(o.Address)
	if err != nil || u.Scheme != "http" || u.Port() == "" {
		return options{}, errNotLoopback
	}
	if ip := net.ParseIP(u.Hostname()); ip == nil || !ip.IsLoopback() {
		return options{}, errNotLoopback
	}
	return o, nil
}

func run(ctx context.Context, o options) (err error) {
	code, found, err := instance.ReadBootstrapCode(o.DataDir)
	if err != nil {
		return err
	}
	if !found {
		return errNoCode
	}
	st, err := store.Open(ctx, o.DataDir, store.Options{ExistingOnly: true})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, st.Close()) }()
	a := &admin{address: o.Address, http: &http.Client{Timeout: requestTimeout}, store: st, stepUps: stepup.New(st)}
	if err := a.bootstrap(ctx, code); err != nil {
		return fmt.Errorf("register the first administrator: %w", err)
	}
	for _, s := range o.Settings {
		key, value, _ := strings.Cut(s, "=")
		if err := a.set(ctx, "/settings/"+key, json.RawMessage(value)); err != nil {
			return err
		}
	}
	var out prepared
	for i := range o.Boards {
		b, err := a.board(ctx, boardKey(i), o.AgentsPerBoard)
		if err != nil {
			return err
		}
		out.Boards = append(out.Boards, b)
	}
	body, err := json.Marshal(out)
	if err != nil {
		return err
	}
	return os.WriteFile(o.Out, body, 0o600)
}

func boardKey(i int) string {
	return "L" + boardLetters[i:i+1]
}

func (a *admin) board(ctx context.Context, key string, agents int) (preparedBoard, error) {
	b := map[string]string{"key": key, "name": "Load test " + key, "default_branch": "main"}
	if err := a.administer(ctx, http.MethodPost, "/boards", b, nil); err != nil {
		return preparedBoard{}, err
	}
	for name, value := range map[string]string{settings.ReviewModel: `"agent"`, settings.PolicyAgentsApproveReady: "true"} {
		if err := a.set(ctx, "/boards/"+key+"/settings/"+name, json.RawMessage(value)); err != nil {
			return preparedBoard{}, err
		}
	}
	var issued preparedBoard
	err := a.administer(ctx, http.MethodPost, "/boards/"+key+"/enrollment-credentials", map[string]int{"max_uses": agents}, &issued)
	issued.Key = key
	return issued, err
}

func (a *admin) set(ctx context.Context, path string, value json.RawMessage) error {
	return a.administer(ctx, http.MethodPut, path, map[string]json.RawMessage{"value": value}, nil)
}

func (a *admin) bootstrap(ctx context.Context, code string) error {
	var begun struct {
		CeremonyID string          `json:"ceremony_id"`
		Options    json.RawMessage `json:"options"`
	}
	if err := a.call(ctx, http.MethodPost, "/bootstrap/begin", map[string]string{"code": code, "name": adminName, "display_name": "Load test"}, &begun); err != nil {
		return err
	}
	u, err := url.Parse(a.address)
	if err != nil {
		return err
	}
	passkeys := passkeytest.New("http://" + net.JoinHostPort(passkey.DefaultRPID, u.Port()))
	credential, _, err := passkeys.Register(begun.Options)
	if err != nil {
		return err
	}
	var signedIn struct {
		CSRFToken string `json:"csrf_token"`
	}
	finish := map[string]any{"ceremony_id": begun.CeremonyID, "name": "Load test", "credential": json.RawMessage(credential)}
	if err := a.call(ctx, http.MethodPost, "/bootstrap/finish", finish, &signedIn); err != nil {
		return err
	}
	if a.cookie == nil {
		return errors.New("the instance set no session cookie")
	}
	a.csrf = signedIn.CSRFToken
	principal, err := session.NewService(a.store, func() int64 { return 0 }).Authenticate(ctx, session.Presented{Value: a.cookie.Value})
	a.sessionID = principal.SessionID
	return err
}

func (a *admin) administer(ctx context.Context, method, path string, payload, out any) error {
	refused, err := a.send(ctx, method, path, payload, "")
	if err != nil {
		return err
	}
	id := refused.Error.Details.StepUpID
	if refused.Error.Code != string(contract.StepUpRequired) || id == "" {
		return fmt.Errorf("%s %s: expected a step-up, got %q %s", method, path, refused.Error.Code, refused.Error.Message)
	}
	if err := a.stepUps.Approve(ctx, id, a.sessionID); err != nil {
		return fmt.Errorf("%s %s: approve the step-up: %w", method, path, err)
	}
	done, err := a.send(ctx, method, path, payload, id)
	if err != nil {
		return err
	}
	return done.into(method, path, out)
}

func (a *admin) call(ctx context.Context, method, path string, payload, out any) error {
	got, err := a.send(ctx, method, path, payload, "")
	if err != nil {
		return err
	}
	return got.into(method, path, out)
}

func (r answer) into(method, path string, out any) error {
	if r.Error.Code != "" {
		return fmt.Errorf("%s %s: %s: %s", method, path, r.Error.Code, r.Error.Message)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(r.Data, out)
}

func (a *admin) send(ctx context.Context, method, path string, payload any, stepUp string) (answer, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return answer{}, err
	}
	req, err := http.NewRequestWithContext(ctx, method, a.address+api.APIPrefix+path, bytes.NewReader(body))
	if err != nil {
		return answer{}, err
	}
	a.requests++
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(api.HeaderIdempotencyKey, fmt.Sprintf("prepare-%d", a.requests))
	if stepUp != "" {
		req.Header.Set(api.HeaderStepUp, stepUp)
	}
	if a.cookie != nil {
		req.AddCookie(a.cookie)
		req.Header.Set(api.HeaderCSRF, a.csrf)
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return answer{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	for _, c := range resp.Cookies() {
		if c.Name == session.CookieName {
			a.cookie = c
		}
	}
	var out answer
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return answer{}, fmt.Errorf("%s %s: status %d: %w", method, path, resp.StatusCode, err)
	}
	return out, nil
}

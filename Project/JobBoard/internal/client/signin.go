package client

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"
)

const (
	SignInPending   = "pending"
	SignInRejected  = "rejected"
	SignInExpired   = "expired"
	SignInCollected = "collected"

	collectWait = time.Minute
)

type InstanceIdentity struct {
	UID  string `json:"instance_uid"`
	Name string `json:"name"`
}

type CLISignIn struct {
	PublicID   string `json:"public_id"`
	UserCode   string `json:"user_code"`
	PollSecret string `json:"poll_secret"`
	ApproveURL string `json:"approve_url"`
	ExpiresIn  int64  `json:"expires_in"`
}

type CollectedSignIn struct {
	Status  string `json:"status"`
	Token   string `json:"token,omitempty"`
	Account string `json:"account,omitempty"`
}

type RevokedToken struct {
	ID int64 `json:"id"`
}

type startSignInRequest struct {
	ClientLabel string `json:"client_label"`
}

type collectSignInRequest struct {
	PollSecret string `json:"poll_secret"`
}

func (c *Client) InstanceIdentity(ctx context.Context) (InstanceIdentity, error) {
	path, err := apiPath("instance")
	if err != nil {
		return InstanceIdentity{}, err
	}
	var out struct {
		Data InstanceIdentity `json:"data"`
	}
	err = c.do(ctx, call{method: http.MethodGet, path: path, public: true}, envelopeInto(&out))
	if err == nil && (out.Data.UID == "" || out.Data.Name == "") {
		err = connectionError("no usable response from the instance at "+c.address, errors.New("the answer has no instance ID or name"))
	}
	if err != nil {
		return InstanceIdentity{}, err
	}
	return out.Data, nil
}

func (c *Client) StartSignIn(ctx context.Context, clientLabel string) (CLISignIn, error) {
	started, err := write[CLISignIn](ctx, c, http.MethodPost, startSignInRequest{ClientLabel: clientLabel}, 0, []WriteOption{withoutToken}, "cli-signins")
	return started.Data, err
}

func (c *Client) CollectSignIn(ctx context.Context, signIn CLISignIn) (CollectedSignIn, error) {
	body := collectSignInRequest{PollSecret: signIn.PollSecret}
	collected, err := write[CollectedSignIn](ctx, c, http.MethodPost, body, c.timeout+collectWait, []WriteOption{withoutToken}, "cli-signins", signIn.PublicID, "collect")
	return collected.Data, err
}

func (c *Client) RevokeToken(ctx context.Context, id int64, opts ...WriteOption) (Acted[RevokedToken], error) {
	return write[RevokedToken](ctx, c, http.MethodDelete, nil, 0, opts, "tokens", strconv.FormatInt(id, 10))
}

func withoutToken(req *call) {
	req.public = true
}

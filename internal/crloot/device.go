package crloot

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"golang.org/x/oauth2"
)

// ClientID is Sidekick's OAuth client id on the guild site.
const ClientID = "cr-sidekick"

// Outcome is how a device authorization ended.
type Outcome int

const (
	// Approved means the credentials are set.
	Approved Outcome = iota
	// Denied means the user (or the site, for a non-officer) refused.
	Denied
	// Expired means the code ran out before approval.
	Expired
)

// deviceFlow is the site's RFC 8628 device authorization, separate from
// Chronicle's own sign-in.
type deviceFlow struct {
	base string
	http *http.Client
	name string // the computer's name, shown on the site's approval page
}

func (d *deviceFlow) config() *oauth2.Config {
	return &oauth2.Config{
		ClientID: ClientID,
		Endpoint: oauth2.Endpoint{
			DeviceAuthURL: d.base + "/api/sidekick/device",
			TokenURL:      d.base + "/api/sidekick/token",
			AuthStyle:     oauth2.AuthStyleInParams,
		},
	}
}

func (d *deviceFlow) context(ctx context.Context) context.Context {
	return context.WithValue(ctx, oauth2.HTTPClient, d.http)
}

// start asks the site for a device and user code.
func (d *deviceFlow) start(ctx context.Context) (*oauth2.DeviceAuthResponse, error) {
	var opts []oauth2.AuthCodeOption
	if d.name != "" {
		opts = append(opts, oauth2.SetAuthURLParam("name", d.name))
	}
	out, err := d.config().DeviceAuth(d.context(ctx), opts...)
	if err == nil && (out.DeviceCode == "" || out.UserCode == "" || out.VerificationURI == "") {
		err = errors.New("cr loot: incomplete device authorization answer")
	}
	return out, err
}

// wait polls the token endpoint until the user approves or denies, or the
// code expires. slow_down and authorization_pending are handled by oauth2.
func (d *deviceFlow) wait(ctx context.Context, device *oauth2.DeviceAuthResponse) (Outcome, *Credentials, error) {
	token, err := d.config().DeviceAccessToken(d.context(ctx), device)
	if err == nil {
		if token == nil || token.AccessToken == "" {
			return Expired, nil, errors.New("cr loot: token answer without access_token")
		}
		name, _ := token.Extra("name").(string)
		return Approved, &Credentials{Server: d.base, Token: token.AccessToken, Name: name}, nil
	}
	var retrieve *oauth2.RetrieveError
	if errors.As(err, &retrieve) {
		switch retrieve.ErrorCode {
		case "access_denied":
			return Denied, nil, nil
		case "expired_token", "invalid_grant":
			return Expired, nil, nil
		}
	}
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return Expired, nil, nil // the code's own expiry, not the caller's
	}
	return Expired, nil, err
}

// VerificationURL is the page the user opens to approve: the site's complete
// URI, or the plain one with the code added.
func VerificationURL(d *oauth2.DeviceAuthResponse) string {
	if d == nil {
		return ""
	}
	if d.VerificationURIComplete != "" {
		return d.VerificationURIComplete
	}
	u, err := url.Parse(d.VerificationURI)
	if err != nil {
		return d.VerificationURI
	}
	q := u.Query()
	q.Set("code", d.UserCode)
	u.RawQuery = q.Encode()
	return u.String()
}

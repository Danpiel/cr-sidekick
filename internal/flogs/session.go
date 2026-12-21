package flogs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// Credentials is the sign-in kept in the system keychain. The access token is never stored.
type Credentials struct {
	RefreshToken string    `json:"refresh_token"`
	UserID       int64     `json:"user_id,omitempty"`
	Username     string    `json:"username,omitempty"`
	SignedInAt   time.Time `json:"signed_in_at"`
}

// Keychain stores the Credentials as one string.
type Keychain struct {
	Load   func() (string, error) // "" when nothing is stored
	Save   func(string) error
	Delete func() error
}

// accessSkew renews an access token this long before it expires.
const accessSkew = time.Minute

// Session is the sign-in to the site: the stored refresh token and the access token it last bought. Its methods
// are safe to call from several goroutines; refreshes are serialized, because the site rotates refresh tokens and
// treats a second use of an old one as theft.
type Session struct {
	Client   *Client
	Keychain Keychain
	Now      func() time.Time // nil is time.Now

	// mu is held while a token is refreshed over the network; view is the sign-in as last seen, for Account, which
	// the window and the poll loop call and must not wait for that.
	mu      sync.Mutex
	view    atomic.Pointer[accountView]
	loaded  bool
	creds   *Credentials
	access  string
	expires time.Time
}

func (s *Session) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// load reads the keychain once. Callers hold s.mu.
func (s *Session) load() error {
	if s.loaded {
		return nil
	}
	raw, err := s.Keychain.Load()
	if err != nil {
		return err
	}
	s.loaded = true
	if raw == "" {
		return nil
	}
	var c Credentials
	if err := json.Unmarshal([]byte(raw), &c); err != nil || c.RefreshToken == "" {
		return nil // unreadable: signed out
	}
	s.creds = &c
	return nil
}

// accountView is an answer of Account.
type accountView struct {
	creds Credentials
	ok    bool
}

// Account is who is signed in, or ok false. While the sign-in is being renewed or given up over the network it answers
// with what it last saw.
func (s *Session) Account() (c Credentials, ok bool, err error) {
	if !s.mu.TryLock() {
		if v := s.view.Load(); v != nil {
			return v.creds, v.ok, nil
		}
		s.mu.Lock()
	}
	defer s.mu.Unlock()
	if err := s.load(); err != nil {
		return Credentials{}, false, err
	}
	v := accountView{ok: s.creds != nil}
	if v.ok {
		v.creds = *s.creds
	}
	s.view.Store(&v)
	return v.creds, v.ok, nil
}

// Marker is a value that is "" while signed out and changes with every new sign-in, but not with token rotation.
// The upload engine compares it to tell a fresh sign-in from the one the site rejected.
func (s *Session) Marker() string {
	c, ok, err := s.Account()
	if err != nil || !ok {
		return ""
	}
	return "flogs:" + strconv.FormatInt(c.UserID, 10) + ":" + strconv.FormatInt(c.SignedInAt.UnixNano(), 10)
}

// AccessToken returns a usable access token, refreshing it when it is about to expire or force is set. A refresh
// the site refuses signs out (the keychain entry is deleted) and returns ErrUnauthorized.
func (s *Session) AccessToken(ctx context.Context, force bool) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.load(); err != nil {
		return "", err
	}
	if s.creds == nil {
		return "", ErrUnauthorized
	}
	if !force && s.access != "" && s.now().Before(s.expires.Add(-accessSkew)) {
		return s.access, nil
	}
	t, err := s.Client.Refresh(ctx, s.creds.RefreshToken)
	if errors.Is(err, ErrUnauthorized) {
		s.forget()
		return "", ErrUnauthorized
	}
	if err != nil {
		return "", err
	}
	if t.RefreshToken != "" && t.RefreshToken != s.creds.RefreshToken {
		next := *s.creds
		next.RefreshToken = t.RefreshToken
		if t.User.Username != "" {
			next.UserID, next.Username = t.User.ID, t.User.Username
		}
		// The old refresh token is dead now: keep the new one before anything else.
		if err := s.save(next); err != nil {
			return "", fmt.Errorf("save the rotated Forever Logs sign-in: %w", err)
		}
	}
	s.setAccess(t)
	return s.access, nil
}

// SignIn runs the browser sign-in and stores it, replacing any earlier one.
func (s *Session) SignIn(ctx context.Context, open func(string)) (Credentials, error) {
	t, err := s.Client.SignIn(ctx, open)
	if err != nil {
		return Credentials{}, err
	}
	if t.RefreshToken == "" {
		return Credentials{}, errors.New("Forever Logs sent no refresh token")
	}
	c := Credentials{RefreshToken: t.RefreshToken, UserID: t.User.ID, Username: t.User.Username, SignedInAt: s.now()}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.save(c); err != nil {
		return Credentials{}, err
	}
	s.loaded = true
	s.setAccess(t)
	return c, nil
}

// SignOut revokes the sign-in on the site (best effort) and forgets it.
func (s *Session) SignOut(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.load(); err != nil {
		return err
	}
	if s.creds != nil {
		_ = s.Client.Revoke(ctx, s.creds.RefreshToken)
	}
	return s.forget()
}

// Guilds lists the signed-in account's guilds.
func (s *Session) Guilds(ctx context.Context) ([]Guild, error) {
	token, err := s.AccessToken(ctx, false)
	if err != nil {
		return nil, err
	}
	guilds, err := s.Client.Guilds(ctx, token)
	if errors.Is(err, ErrUnauthorized) {
		if token, err = s.AccessToken(ctx, true); err != nil {
			return nil, err
		}
		guilds, err = s.Client.Guilds(ctx, token)
	}
	return guilds, err
}

// Upload sends one log with a current access token, renewing it once if the site turns it down.
func (s *Session) Upload(ctx context.Context, u Upload) (Result, error) {
	token, err := s.AccessToken(ctx, false)
	if err != nil {
		return Result{}, err
	}
	res, err := s.Client.Upload(ctx, token, u)
	if errors.Is(err, ErrUnauthorized) {
		if token, err = s.AccessToken(ctx, true); err != nil {
			return Result{}, err
		}
		res, err = s.Client.Upload(ctx, token, u)
	}
	return res, err
}

func (s *Session) setAccess(t Tokens) {
	s.access = t.AccessToken
	ttl := time.Duration(t.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = time.Hour
	}
	s.expires = s.now().Add(ttl)
}

// save stores c. Callers hold s.mu.
func (s *Session) save(c Credentials) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if err := s.Keychain.Save(string(b)); err != nil {
		return err
	}
	s.creds = &c
	return nil
}

// forget drops the sign-in here and in the keychain. Callers hold s.mu.
func (s *Session) forget() error {
	s.creds = nil
	s.access = ""
	s.expires = time.Time{}
	return s.Keychain.Delete()
}

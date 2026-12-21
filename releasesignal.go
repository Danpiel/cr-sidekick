package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Danpiel/cr-sidekick/internal/addon"
	"github.com/Danpiel/cr-sidekick/internal/store"
)

// The news of a new guild addon release comes from the guild site instead of a check every hour: Sidekick keeps a
// connection to it open (GET /api/sidekick/events, Server-Sent Events), with or without the site's token, and says
// in its address which version of the addon its game folder has and what it does with updates (addonReport). When a
// release comes out, the site sends "update" at once and again every few minutes until Sidekick connects with that
// version installed. Sidekick then checks GitHub and installs as before (checkAddonOnce); every change of what it has
// reconnects, which is how the site hears the new version (kickReleaseReport). The connection comes back by itself:
// after a dropped one at once, after an error with a growing pause.

const (
	releaseQuiet   = 70 * time.Second // the site sends a ping every 25 s: this long without one is a dead connection
	releaseBackoff = 5 * time.Second
	releaseMaxWait = 2 * time.Minute
)

var releaseHTTP = &http.Client{Transport: &http.Transport{
	Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: 30 * time.Second, IdleConnTimeout: 90 * time.Second,
	DialContext: (&net.Dialer{Timeout: 30 * time.Second}).DialContext, TLSHandshakeTimeout: 30 * time.Second,
}}

// listenReleases keeps the connection to the guild site for the news of addon releases until ctx ends.
func (a *app) listenReleases(ctx context.Context) {
	wait := releaseBackoff
	for {
		err := a.releaseStream(ctx)
		if ctx.Err() != nil {
			return
		}
		pause := time.Second // a change of what Sidekick has, or the site ended it: back at once
		if err != nil {
			a.logger.Debug("guild addon release news", "err", err, "retry_in", wait)
			pause, wait = wait, min(2*wait, releaseMaxWait)
		} else {
			wait = releaseBackoff
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
	}
}

// kickReleaseReport makes the connection come back with what Sidekick has now: an install, a staged update, the
// automatic updates switched.
func (a *app) kickReleaseReport() {
	if a.releaseKick == nil {
		return
	}
	select {
	case a.releaseKick <- struct{}{}:
	default:
	}
}

// releaseStream is one connection: it returns nil when Sidekick's report changed or the site closed it, an error
// otherwise.
func (a *app) releaseStream(ctx context.Context) error {
	id, err := a.siteClientID()
	if err != nil {
		return err
	}
	have, state := a.addonReport()
	q := url.Values{"id": {id}, "sidekick": {strings.TrimPrefix(version, "v")}, "addon": {have}, "state": {state}}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(a.siteURL, "/")+"/api/sidekick/events?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("User-Agent", "CR-Sidekick/"+version)
	resp, err := releaseHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("guild site: %s", resp.Status)
	}
	alive := make(chan struct{}, 1)
	ended := make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		name, data := "", ""
		for sc.Scan() {
			select {
			case alive <- struct{}{}:
			default:
			}
			switch line := sc.Text(); {
			case strings.HasPrefix(line, "event:"):
				name = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			case strings.HasPrefix(line, "data:"):
				data = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			case line == "":
				if name != "" {
					a.releaseEvent(ctx, name, data)
				}
				name, data = "", ""
			}
		}
		ended <- sc.Err()
	}()
	quiet := time.NewTimer(releaseQuiet)
	defer quiet.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-ended:
			return err
		case <-a.releaseKick:
			return nil // connect again with the new report
		case <-alive:
			if !quiet.Stop() {
				<-quiet.C
			}
			quiet.Reset(releaseQuiet)
		case <-quiet.C:
			return errors.New("guild site: no news for too long")
		}
	}
}

// releaseEvent handles an event of the guild site: "update" (a newer addon) checks GitHub and installs as the
// automatic update decides.
func (a *app) releaseEvent(ctx context.Context, name, data string) {
	if name != "update" {
		return
	}
	var in struct {
		Addon string `json:"addon"`
	}
	_ = json.Unmarshal([]byte(data), &in)
	a.logger.Info("the guild site tells of a new guild addon", "version", in.Addon)
	news := a.addonNews
	if news == nil {
		news = a.checkAddonOnce
	}
	go news(ctx)
}

// addonReport is the guild addon's version in the game folders and what Sidekick does with its updates
// (addonReportFor).
func (a *app) addonReport() (string, string) {
	off := a.store.Get().AddonAutoUpdateOff
	a.addonMu.Lock()
	staged := len(a.addonStaged) > 0
	a.addonMu.Unlock()
	return addonReportFor(a.lootInstallDirs(), off, staged)
}

// addonReportFor is the report of the addon in dirs: "ok" (Sidekick updates it by itself), "staged" (a newer one
// waits for the game to close), "off" (switched off on this computer), "dev" (only development copies), "none" (no
// addon), with the version; with several folders the oldest version Sidekick updates counts.
func addonReportFor(dirs []string, off, staged bool) (string, string) {
	have, dev := "", ""
	for _, dir := range dirs {
		found, ok := addon.Find(dir)
		switch {
		case !ok:
		case found.Dev:
			dev = found.Version
		case have == "" || addon.Newer(have, found.Version):
			have = found.Version
		}
	}
	switch {
	case have == "" && dev != "":
		return dev, "dev"
	case have == "":
		return "", "none"
	case off:
		return have, "off"
	case staged:
		return have, "staged"
	}
	return have, "ok"
}

// siteClientID is this Sidekick's own id for the guild site: random, made once, not tied to any account.
func (a *app) siteClientID() (string, error) {
	if id := a.store.Get().SiteClientID; id != "" {
		return id, nil
	}
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	id := "sk-" + hex.EncodeToString(b)
	if err := a.store.Update(func(s *store.State) {
		if s.SiteClientID == "" {
			s.SiteClientID = id
		}
	}); err != nil {
		return "", err
	}
	return a.store.Get().SiteClientID, nil
}

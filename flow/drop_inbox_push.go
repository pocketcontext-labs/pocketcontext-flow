package flow

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	inboxPushPath     = "/_drop/inbox"
	inboxPushDebounce = 150 * time.Millisecond
	inboxPushTimeout  = 3 * time.Second
)

// detectInboxPushEndpoint returns the loopback host-services URL for pushing
// drop.inbox/v1 snapshots (from DROP_INBOX_ENDPOINT or NibRunner's
// AWS_ENDPOINT_URL_S3 host-services bridge), or "" when not running on Drop.
func detectInboxPushEndpoint() string {
	for _, env := range []string{"DROP_INBOX_ENDPOINT", "AWS_ENDPOINT_URL_S3"} {
		raw := strings.TrimSpace(os.Getenv(env))
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Port() == "" {
			continue
		}
		ip := net.ParseIP(u.Hostname())
		if ip == nil || !ip.IsLoopback() {
			continue
		}
		return strings.TrimRight(raw, "/") + inboxPushPath
	}
	return ""
}

// inboxPusher coalesces workflow state transitions and pushes fresh, redacted
// drop.inbox/v1 snapshots over the loopback host-services channel so Drop's
// Action Inbox updates in real time without polling or cold-waking VMs.
type inboxPusher struct {
	endpoint  string
	client    *http.Client
	build     func() (inboxSnapshot, error)
	debounce  time.Duration
	triggerCh chan struct{}
	wg        sync.WaitGroup

	mu           sync.Mutex
	lastRevision string
	lastPushed   bool
}

func newInboxPusher(endpoint string, build func() (inboxSnapshot, error)) *inboxPusher {
	return &inboxPusher{
		endpoint: endpoint,
		client: &http.Client{
			Timeout: inboxPushTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		build:     build,
		debounce:  inboxPushDebounce,
		triggerCh: make(chan struct{}, 1),
	}
}

func (p *inboxPusher) Start(ctx context.Context) {
	if p == nil || p.endpoint == "" {
		return
	}
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		// Initial best-effort push after boot so newly started/upgraded apps
		// populate Drop's inbox projection immediately.
		select {
		case <-ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
			_ = p.PushNow(ctx, false)
		}

		for {
			select {
			case <-ctx.Done():
				return
			case <-p.triggerCh:
				timer := time.NewTimer(p.debounce)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
				// Drain any coalesced trigger that arrived during debounce.
				select {
				case <-p.triggerCh:
				default:
				}
				if err := p.PushNow(ctx, false); err != nil && ctx.Err() == nil {
					// One quick retry on transient host-services hiccup.
					retry := time.NewTimer(750 * time.Millisecond)
					select {
					case <-ctx.Done():
						retry.Stop()
						return
					case <-retry.C:
						_ = p.PushNow(ctx, false)
					}
				}
			}
		}
	}()
}

func (p *inboxPusher) Wait() {
	if p == nil {
		return
	}
	p.wg.Wait()
}

func (p *inboxPusher) Trigger() {
	if p == nil || p.endpoint == "" {
		return
	}
	select {
	case p.triggerCh <- struct{}{}:
	default:
	}
}

func (p *inboxPusher) PushNow(ctx context.Context, force bool) error {
	if p == nil || p.endpoint == "" {
		return nil
	}
	snap, err := p.build()
	if err != nil {
		return err
	}
	p.mu.Lock()
	if !force && p.lastPushed && snap.Revision != "" && snap.Revision == p.lastRevision {
		p.mu.Unlock()
		return nil
	}
	p.mu.Unlock()

	raw, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	if len(raw) > inboxMaxSnapshotBytes {
		return fmt.Errorf("inbox snapshot exceeds %d bytes", inboxMaxSnapshotBytes)
	}

	reqCtx, cancel := context.WithTimeout(ctx, inboxPushTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, p.endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("inbox push returned HTTP %d", resp.StatusCode)
	}
	p.mu.Lock()
	p.lastRevision = snap.Revision
	p.lastPushed = true
	p.mu.Unlock()
	return nil
}

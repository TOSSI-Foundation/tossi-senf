// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/models"
	"github.com/TOSSI-Foundation/tossi-senf/internal/sbi"
)

// notifier sends the notifications of one subscription in order
// (Nsenf_SensingService_Notify, TS 29.545 6.1.5.2): POST to notifUri,
// 204 expected, 307/308 followed to the Location (TS 29.500 6.10.9),
// three retries with backoff, then failed is called.
type notifier struct {
	client  *http.Client
	log     *slog.Logger
	queue   chan models.SensingServiceNotification
	uri     func() string
	failed  func(error)
	backoff []time.Duration
	timeout time.Duration
	done    chan struct{}
	// ctx is cancelled by abort: the in-flight POST stops and nothing queued
	// is sent any more
	ctx    context.Context
	cancel context.CancelFunc
	once   sync.Once
}

func newNotifier(c *http.Client, log *slog.Logger, uri func() string, failed func(error)) *notifier {
	n := &notifier{
		client: c, log: log.With("part", "notify"), queue: make(chan models.SensingServiceNotification, 64), uri: uri,
		failed: failed, backoff: []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second},
		timeout: 2 * time.Second, done: make(chan struct{}),
	}
	n.ctx, n.cancel = context.WithCancel(context.Background())
	go n.run()
	return n
}

// send queues a notification; when the queue is full the oldest report is
// dropped (a slow consumer must not block the processing).
func (n *notifier) send(m models.SensingServiceNotification) {
	for {
		select {
		case n.queue <- m:
			return
		default:
			select {
			case old := <-n.queue:
				n.log.Warn("notification dropped, consumer too slow", "notif_corre_id", old.NotifCorreID)
			default:
			}
		}
	}
}

// close stops the notifier after the queued notifications are sent.
func (n *notifier) close() {
	n.once.Do(func() { close(n.queue) })
	<-n.done
}

// abort stops the notifier at once: queued notifications are dropped, an
// in-flight POST is cancelled, and abort returns when nothing more can be
// sent. Used when the AF unsubscribes (TS 29.545 5.2.2.3): no notification
// may follow the answer to its DELETE.
func (n *notifier) abort() {
	n.cancel()
	n.once.Do(func() { close(n.queue) })
	<-n.done
}

func (n *notifier) run() {
	defer close(n.done)
	for m := range n.queue {
		if n.ctx.Err() != nil {
			continue // aborted: drop what is queued
		}
		body, err := json.Marshal(m)
		if err != nil {
			n.log.Error("Notification not encoded", "err", err)
			continue
		}
		var last error
		for attempt := 0; attempt <= len(n.backoff) && n.ctx.Err() == nil; attempt++ {
			if attempt > 0 {
				select {
				case <-time.After(n.backoff[attempt-1]):
				case <-n.ctx.Done():
				}
				if n.ctx.Err() != nil {
					break
				}
			}
			if last = n.post(n.uri(), body, 0); last == nil {
				break
			}
			n.log.Warn("notification failed", "attempt", attempt+1, "err", last)
		}
		if last != nil && n.ctx.Err() == nil {
			n.failed(last)
			for range n.queue { // drain; the subscription is ending
			}
			return
		}
	}
}

func (n *notifier) post(uri string, body []byte, hops int) error {
	ctx, cancel := context.WithTimeout(n.ctx, n.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uri, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", sbi.ContentJSON)
	resp, err := n.client.Do(req)
	if err != nil {
		return err
	}
	if _, err := io.Copy(io.Discard, io.LimitReader(resp.Body, sbi.MaxBodyBytes)); err != nil {
		n.log.Debug("notification answer body", "err", err)
	}
	if err := resp.Body.Close(); err != nil {
		n.log.Debug("notification answer close", "err", err)
	}
	switch {
	case resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusOK:
		return nil
	case (resp.StatusCode == http.StatusTemporaryRedirect || resp.StatusCode == http.StatusPermanentRedirect) && hops < 3:
		loc := resp.Header.Get("Location")
		if loc == "" {
			return fmt.Errorf("%d without Location", resp.StatusCode)
		}
		return n.post(loc, body, hops+1)
	default:
		return fmt.Errorf("notification answered %d", resp.StatusCode)
	}
}

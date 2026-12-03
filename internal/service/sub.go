// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/area"
	"github.com/TOSSI-Foundation/tossi-senf/internal/expose"
	"github.com/TOSSI-Foundation/tossi-senf/internal/fusion"
	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/models"
	"github.com/TOSSI-Foundation/tossi-senf/internal/track"
)

// sub is one sensing service subscription. Its state is owned by run; the
// other goroutines talk to it through the inbox.
type sub struct {
	id    string
	svc   *Service
	log   *slog.Logger
	inbox chan any
	done  chan struct{}

	// owned by run
	model    models.SensingServiceSubscription
	frame    geo.Frame
	areas    []area.Area
	tracker  *track.Manager
	t0       time.Time // time origin of the tracker
	started  bool      // measurements running at the source
	reports  int
	rounds   int
	next     time.Time // next periodic report
	ev       eventState
	notifier *notifier
	// unsubscribed: ended by the AF's DELETE, queued notifications dropped
	unsubscribed bool
	ended        bool
}

type (
	roundMsg struct{ r Round }
	failMsg  struct {
		cause  models.FailTermCause
		detail string
	}
	updateMsg struct {
		model models.SensingServiceSubscription
		areas []area.Area
		reply chan error
	}
	stopMsg   struct{ reply chan struct{} }
	notifFail struct{ err error }
	// shutdownMsg: the SenF is stopping; the AF is told its subscription ended (TerminationInd), then it ends
	shutdownMsg struct{ reply chan struct{} }
)

// Round and Failed make sub a Sink for its source.
func (s *sub) Round(r Round) { s.post(roundMsg{r}) }

// Failed is called by the source when the sensing entities stop.
func (s *sub) Failed(c models.FailTermCause, d string) { s.post(failMsg{c, d}) }

func (s *sub) post(m any) {
	select {
	case s.inbox <- m:
	case <-s.done:
	}
}

func (s *sub) request() Request {
	iv := s.svc.cfg.MeasurementInterval
	return Request{ID: s.id, Frame: s.frame, Areas: s.areas, Interval: iv, Perf: s.model.SensPerfParams}
}

// run is the subscription's goroutine.
func (s *sub) run() {
	defer close(s.done)
	tick := time.NewTicker(s.svc.cfg.Tick)
	defer tick.Stop()
	s.housekeeping(s.svc.now())
	for !s.ended {
		select {
		case m := <-s.inbox:
			switch m := m.(type) {
			case roundMsg:
				s.onRound(m.r)
			case failMsg:
				s.terminate(m.cause, true)
			case updateMsg:
				m.reply <- s.update(m)
			case notifFail:
				s.log.Warn("notification target unreachable, subscription ended", "err", m.err)
				s.terminate("", false)
			case stopMsg:
				// the AF unsubscribed: nothing may be sent after the answer
				s.unsubscribed = true
				s.terminate("", false)
				close(m.reply)
			case shutdownMsg:
				// the SenF is stopping (a restart, new settings): the AF is told, so it never waits for notifications
				// from a subscription that is gone (live 2026-11-28: subscribed, the SenF restarted, nothing ever came)
				s.terminate(models.CauseUnspecified, true)
				s.notifier.close() // sent before the SenF goes (bounded by Shutdown's wait)
				close(m.reply)
			case snapshotMsg:
				m.f()
			}
		case <-tick.C:
			s.housekeeping(s.svc.now())
		}
	}
	// answer stop requests that raced with the end
	for {
		select {
		case m := <-s.inbox:
			if st, ok := m.(stopMsg); ok {
				close(st.reply)
			}
			if sd, ok := m.(shutdownMsg); ok {
				close(sd.reply)
			}
			if u, ok := m.(updateMsg); ok {
				u.reply <- errEnded
			}
		default:
			return
		}
	}
}

var errEnded = fmt.Errorf("subscription ended")

// housekeeping starts measurements when the time window opens, ends the
// subscription when it closes or authorization is revoked, and sends the
// time driven reports.
func (s *sub) housekeeping(now time.Time) {
	rp := s.model.SensRepParams
	if rp.TimeWindow != nil && !now.Before(rp.TimeWindow.StopTime) {
		s.terminate("", true)
		return
	}
	if rej := s.svc.cfg.Auth.StillAllowed(s.model.AfID, now); rej != nil {
		s.log.Info("authorization revoked", "cause", rej.Cause)
		s.terminate(rej.Cause, true)
		return
	}
	if !s.started && (rp.TimeWindow == nil || !now.Before(rp.TimeWindow.StartTime)) {
		if err := s.svc.src.Start(s.request(), s); err != nil {
			s.log.Warn("sensing entities cannot start", "err", err)
			s.terminate(models.CauseAreaNotServable, true)
			return
		}
		s.started = true
		s.next = now.Add(s.interval())
	}
	if !s.started {
		return
	}
	switch rp.RepMode {
	case models.Periodic:
		if !now.Before(s.next) {
			s.next = s.next.Add(s.interval())
			s.report(s.objects(), false)
		}
	case models.OneTime:
		if rp.ExpectedRepTime != nil && !now.Before(*rp.ExpectedRepTime) {
			s.report(s.objects(), true)
		}
	case models.EventTrigger:
		s.timeEvents(now)
	}
}

func (s *sub) interval() time.Duration {
	if iv := s.model.SensRepParams.RepInterval; iv != nil {
		return time.Duration(*iv) * time.Second
	}
	return time.Second
}

func (s *sub) onRound(r Round) {
	if !s.started {
		return
	}
	s.rounds++
	s.svc.keepRound(r) // the echo points, for the NMS's Range-Doppler view
	groups := fusion.Round(r.TRPs, r.Points, s.svc.cfg.Fusion, r.Covering)
	s.tracker.Step(r.Time.Sub(s.t0).Seconds(), r.TRPs, groups)
	rp := s.model.SensRepParams
	switch rp.RepMode {
	case models.OneTime:
		// without an expected time: report once objects are confirmed, or
		// after OneTimeRounds rounds (possibly an empty result)
		if rp.ExpectedRepTime == nil && (len(s.objects()) > 0 || s.rounds >= s.svc.cfg.OneTimeRounds) {
			s.report(s.objects(), true)
		}
	case models.EventTrigger:
		s.objectEvents()
	}
}

// objects are the confirmed tracks inside a target sensing area.
func (s *sub) objects() []*track.Track {
	var out []*track.Track
	for _, tr := range s.tracker.Confirmed() {
		for _, a := range s.areas {
			if a.ContainsENU(tr.State.Position()) {
				out = append(out, tr)
				break
			}
		}
	}
	return out
}

// report sends a sensing report; last ends the subscription with it.
func (s *sub) report(trs []*track.Track, last bool) {
	s.reports++
	results := make([]models.SensingResult, 0, len(trs))
	for _, tr := range trs {
		detect := s.t0.Add(time.Duration(tr.Updated * float64(time.Second)))
		results = append(results, expose.Result(s.frame, tr, detect, s.svc.cfg.Confidence))
	}
	rep := &models.SensingReport{
		ReportIdentifier: fmt.Sprintf("%s-%d", s.id, s.reports),
		SensingResults:   results,
		RepSensPerfParam: expose.Performance(s.frame, trs),
	}
	if mx := s.model.SensRepParams.MaxRepNum; mx != nil && s.reports >= *mx {
		last = true
	}
	n := models.SensingServiceNotification{NotifCorreID: s.model.NotifCorreID, SensingReport: rep}
	if last {
		n.TerminationInd = true
	}
	// the first and the last report of a subscription are events (INFO); the ones between are traffic (DEBUG), as in
	// every TossiCore NF
	level := slog.LevelDebug
	if s.reports == 1 || last {
		level = slog.LevelInfo
	}
	s.log.Log(context.Background(), level, "Sensing report", "report", rep.ReportIdentifier, "objects", len(results), "last", last)
	s.notifier.send(n)
	if last {
		s.end()
	}
}

// terminate ends the subscription. notify sends the termination
// indication (the SenF ended it, TS 29.545 5.2.2.4.2); an AF delete or a
// failed notification target does not.
func (s *sub) terminate(cause models.FailTermCause, notify bool) {
	if s.ended {
		return
	}
	if notify {
		s.notifier.send(models.SensingServiceNotification{NotifCorreID: s.model.NotifCorreID, Cause: cause, TerminationInd: true})
	}
	s.end()
}

func (s *sub) end() {
	s.ended = true
	if s.started {
		s.svc.src.Stop(s.id)
	}
	s.svc.forget(s.id)
	if s.unsubscribed {
		s.notifier.abort()
	} else {
		go s.notifier.close()
	}
	s.log.Info("subscription ended", "reports", s.reports)
}

func (s *sub) update(m updateMsg) error {
	s.model, s.areas = m.model, m.areas
	s.ev = eventState{}
	if s.started {
		return s.svc.src.Modify(s.request())
	}
	return nil
}

// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/models"
	"github.com/TOSSI-Foundation/tossi-senf/internal/track"
)

// eventState holds the two round hysteresis of docs/senf-math.md 6.2: a
// state changes only when two consecutive rounds agree, and the event fires
// on the change.
type eventState struct {
	inside   map[string]*hyst // object inside the 3D target area
	inBand   map[string]*hyst // object (horizontally inside) within the altitude band
	countUp  hyst             // number of objects above numObjThrUp
	countLow hyst             // number of objects below numObjThrDown
	timeDone map[int]bool     // TIME_REACHED conditions already reported
}

// hyst is a debounced boolean.
type hyst struct {
	state, pending bool
	count          int
}

// step feeds one observation and reports a change of the agreed state.
func (h *hyst) step(v bool) (changed bool) {
	if v == h.state {
		h.count = 0
		return false
	}
	if h.count == 0 || v != h.pending {
		h.pending, h.count = v, 1
		return false
	}
	h.count++
	if h.count >= 2 {
		h.state, h.count = v, 0
		return true
	}
	return false
}

func (s *sub) conditions() []models.SensingEventCondition {
	return s.model.SensRepParams.EventCondList
}

// objectEvents evaluates the position based conditions after a round and
// sends one report with the objects concerned when any fired.
func (s *sub) objectEvents() {
	e := &s.ev
	if e.inside == nil {
		e.inside, e.inBand = map[string]*hyst{}, map[string]*hyst{}
	}
	confirmed := s.tracker.Confirmed()
	fired := map[*track.Track]bool{}
	want := map[models.SensingEvent]bool{}
	for _, c := range s.conditions() {
		want[c.EventType] = true
	}
	alive := map[string]bool{}
	for _, tr := range confirmed {
		alive[tr.ID] = true
		p := tr.State.Position()
		in, horiz := false, false
		for _, a := range s.areas {
			if a.ContainsENU(p) {
				in = true
			}
			if a.HorizontallyContainsENU(p) {
				horiz = true
			}
		}
		// a new object starts outside: one first seen inside has entered
		hi := e.inside[tr.ID]
		if hi == nil {
			hi = &hyst{}
			e.inside[tr.ID] = hi
		}
		if hi.step(in) {
			if (in && want[models.EventObjectEntering]) || (!in && want[models.EventObjectLeaving]) {
				fired[tr] = true
			}
		}
		if horiz {
			hb := e.inBand[tr.ID]
			if hb == nil {
				hb = &hyst{}
				e.inBand[tr.ID] = hb
			}
			h := s.frame.ENUToGeodetic(p).H
			band := false
			for _, a := range s.areas {
				if a.HorizontallyContainsENU(p) && a.InBand(h) {
					band = true
				}
			}
			if hb.step(band) {
				if (band && want[models.EventAltitudeEntering]) || (!band && want[models.EventAltitudeLeaving]) {
					fired[tr] = true
				}
			}
		}
	}
	for id := range e.inside {
		if !alive[id] {
			delete(e.inside, id)
			delete(e.inBand, id)
		}
	}
	objs := s.objects()
	countFired := false
	for _, c := range s.conditions() {
		if c.EventType != models.EventObjectCountExceeded || c.EventInfo == nil || c.EventInfo.NumObjThrUp == nil {
			continue
		}
		if e.countUp.step(len(objs) > *c.EventInfo.NumObjThrUp) && e.countUp.state {
			countFired = true
		}
		if d := c.EventInfo.NumObjThrDown; d != nil {
			if e.countLow.step(len(objs) < *d) && e.countLow.state {
				countFired = true
			}
		}
	}
	switch {
	case countFired:
		s.report(objs, false)
	case len(fired) > 0:
		var trs []*track.Track
		for _, tr := range confirmed {
			if fired[tr] {
				trs = append(trs, tr)
			}
		}
		s.report(trs, false)
	}
}

// timeEvents reports TIME_REACHED once per condition.
func (s *sub) timeEvents(now time.Time) {
	if s.ev.timeDone == nil {
		s.ev.timeDone = map[int]bool{}
	}
	for i, c := range s.conditions() {
		if c.EventType != models.EventTimeReached || s.ev.timeDone[i] || c.EventInfo == nil || c.EventInfo.ReqTime == nil {
			continue
		}
		if !now.Before(*c.EventInfo.ReqTime) {
			s.ev.timeDone[i] = true
			s.report(s.objects(), false)
		}
	}
}

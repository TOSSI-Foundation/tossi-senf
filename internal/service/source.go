// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"time"

	"github.com/TOSSI-Foundation/tossi-senf/internal/area"
	"github.com/TOSSI-Foundation/tossi-senf/internal/fusion"
	"github.com/TOSSI-Foundation/tossi-senf/internal/geo"
	"github.com/TOSSI-Foundation/tossi-senf/internal/models"
)

// ErrNoSenE means no sensing entity (gNB) can serve the target area
// (TS 23.137 5.2.2; TS 29.545 application error NO_AVAILABLE_SENE).
var ErrNoSenE = errors.New("no sensing entity can serve the target area")

// Request is what the SenF asks the sensing entities for one subscription:
// the areas to sense, how often, and the wanted performance (TS 23.137 5.5).
type Request struct {
	ID       string
	Frame    geo.Frame
	Areas    []area.Area
	Interval time.Duration
	Perf     *models.SensingPerfParams
}

// Round is one set of measurements from the selected sensing entities for
// the same reporting instant, in the subscription frame.
type Round struct {
	Time     time.Time
	TRPs     []fusion.TRP
	Points   []fusion.Point
	Covering func(geo.Vec3) int // TRPs covering a position (vote, math 4.4)
}

// Sink receives the measurements of a subscription.
type Sink interface {
	Round(Round)
	// Failed reports that the sensing entities can no longer serve the
	// request (TS 23.137 6.2.3, gNB triggered release).
	Failed(cause models.FailTermCause, detail string)
}

// Source is the sensing entity side: the Ns interface towards the gNBs
// (TS 38.483), or a simulator in tests and demonstrations.
type Source interface {
	// Available reports ErrNoSenE when no sensing entity covers the areas.
	Available(frame geo.Frame, areas []area.Area) error
	// Start selects the sensing entities and starts the measurements
	// (Sensing Initiation, TS 38.483 8.3.3).
	Start(req Request, sink Sink) error
	// Modify changes an ongoing measurement (Sensing Modification, 8.3.4).
	Modify(req Request) error
	// Stop ends it (Sensing Abort, 8.3.1).
	Stop(id string)
}

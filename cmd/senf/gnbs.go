// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package main

// GET /gnbs (beside /metrics): the gNBs that sense for this SenF, as they said in Ns Setup — their supported areas
// (centre, radius, altitude band) and their TRPs (positions). The NMS fills the Sensing page from it: the area an AF
// may ask about is where these gNBs sense (operator 2026-11-28: "where does this data come from? a default").

import (
	"github.com/TOSSI-Foundation/tossi-senf/internal/gad"
	"github.com/TOSSI-Foundation/tossi-senf/internal/ns"
	"github.com/TOSSI-Foundation/tossi-senf/internal/nsap"
)

// nsGNBs lists the gNBs on Ns (set when the source is Ns; nil for the simulated sources).
var nsGNBs func() []*ns.GNB

// senfRounds: the last measurement rounds' echo points (GET /rounds), set once the service exists.
var senfRounds func() any

type areaView struct {
	Lat     float64      `json:"lat"`
	Lon     float64      `json:"lon"`
	RadiusM float64      `json:"radius_m,omitempty"`
	Polygon [][2]float64 `json:"polygon,omitempty"`
	MinAltM *int         `json:"min_alt_m,omitempty"`
	MaxAltM *int         `json:"max_alt_m,omitempty"`
}

type trpView struct {
	ID   int     `json:"id"`
	Lat  float64 `json:"lat"`
	Lon  float64 `json:"lon"`
	AltM float64 `json:"alt_m"`
}

type gnbView struct {
	ID    string     `json:"id"`
	Name  string     `json:"name,omitempty"`
	Areas []areaView `json:"areas"`
	TRPs  []trpView  `json:"trps"`
}

func viewArea(a nsap.Area) (areaView, bool) {
	var v areaView
	switch {
	case a.Circle != nil:
		s, err := gad.Decode(a.Circle.Reference)
		if err != nil {
			return v, false
		}
		v.Lat, v.Lon, v.RadiusM = s.Point.Lat, s.Point.Lon, float64(a.Circle.Radius)*50 // 50 m steps
	case a.Polygon != nil:
		s, err := gad.Decode(a.Polygon)
		if err != nil || len(s.Polygon) == 0 {
			return v, false
		}
		for _, p := range s.Polygon {
			v.Polygon = append(v.Polygon, [2]float64{p.Lat, p.Lon})
			v.Lat += p.Lat / float64(len(s.Polygon))
			v.Lon += p.Lon / float64(len(s.Polygon))
		}
	default:
		return v, false
	}
	if a.Altitude != nil {
		lo, hi := a.Altitude.Lower, a.Altitude.Higher
		v.MinAltM, v.MaxAltM = &lo, &hi
	}
	return v, true
}

func viewGNBs(list []*ns.GNB) []gnbView {
	out := make([]gnbView, 0, len(list))
	for _, g := range list {
		v := gnbView{ID: g.Key, Name: g.Name, Areas: []areaView{}, TRPs: []trpView{}}
		for _, a := range g.Areas {
			if av, ok := viewArea(a); ok {
				v.Areas = append(v.Areas, av)
			}
		}
		for _, t := range g.TRPs {
			if s, err := gad.Decode(t.Position); err == nil {
				v.TRPs = append(v.TRPs, trpView{ID: t.ID, Lat: s.Point.Lat, Lon: s.Point.Lon, AltM: s.Altitude})
			}
		}
		out = append(out, v)
	}
	return out
}

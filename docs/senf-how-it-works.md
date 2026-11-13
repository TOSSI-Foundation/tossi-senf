<!--
SPDX-FileCopyrightText: 2026 TOSSI Foundation
SPDX-License-Identifier: Apache-2.0
-->

# How the SenF works

The end to end flow of a sensing service in TOSSI Core, with the
specification clause behind each step. Details: `docs/senf-plan.md`
(design), `docs/senf-math.md` (formulas), `docs/senf-architecture.md`
(software).

## Two points first

- The gNB does not send radio waveforms to the SenF. It does the radar
  signal processing itself and sends a short list of detected points (TR
  38.765 "Level C"). Raw waveforms (Level A) would be gigabits per report
  and were rejected by RAN (TR 38.765 clause 7.4, clause 9).
- The SenF does not make a map of the environment. It produces a list of
  tracked objects (drones): position, velocity, a stable object ID and
  accuracy, inside the area the AF asked for (TS 23.137 table 5.4.3-1).

## Flow

```
AF ──POST subscription──▶ SenF ──SENSING REQUEST──▶ gNBs   (radar: points)
AF ◀──notify: objects─── SenF ◀──SENSING REPORT──── gNBs   every ~1 s
          (locate → cluster → associate → vote → fuse → track → WGS 84)
```

0. **Set up.** Each gNB opens an SCTP association to the SenF and sends NS
   SETUP REQUEST with its Global gNB ID and the 3D area it can sense (TS
   38.483 8.2.1, TS 38.482 clause 7). The SenF registers in the NRF as
   NF type `SENF` with its service area (TS 29.510, TS 23.137 5.2.1).
1. **Request.** An AF (for example a UTM protecting an airport) sends
   `POST {apiRoot}/nsenf-sensing/v1/subscriptions` with the target area
   (polygon and altitude range), the sensing type (object detection or
   tracking), the time window, the reporting mode (one time, periodic,
   event) and optionally the wanted accuracy (TS 29.545 6.1.3.2, TS 23.137
   table 5.4.2-1). An AF outside the operator uses the NEF
   (`3gpp-sensing`, TS 29.522 5.49), which calls the SenF on its behalf.
2. **Authorization.** The SenF checks the AF against its authorization
   data: AF ID, allowed and forbidden areas, allowed time, allowed sensing
   types. It answers 201 Created, or 403 with a cause such as
   `SENSING_NOT_AUTHORIZED` (TS 23.137 5.1.2, TS 29.545 6.1.7.3).
3. **gNB selection.** The SenF picks the gNBs whose sensing area overlaps
   the target area; 503 `NO_AVAILABLE_SENE` if none (TS 23.137 5.2.2).
4. **Sensing request.** For each gNB: SENSING REQUEST with a measurement
   ID, the area, periodic reporting (for example 1024 ms) and the
   performance wanted (TS 38.483 8.3.3).
5. **Radar in the gNB.** Each TRP sends a known reference signal and
   listens to its own echoes (mono-static sensing). Range-Doppler
   processing, CFAR detection and angle estimation give, per detected
   echo: range, radial velocity, azimuth, zenith, power and confidence.
6. **Sensing report.** Every period the gNB sends SENSING REPORT with the
   points (TS 38.483 8.3.5).
7. **SenF processing** (`internal/fusion`, `internal/track`):
   1. locate each point in one local East-North-Up frame, with its
      uncertainty (math 3.1, 4.1);
   2. cluster the points of each TRP (several echoes of one drone become
      one detection, DBSCAN, 4.2);
   3. associate detections of different TRPs within 20 m (4.3);
   4. vote: a group seen by at least two TRPs may start a new object
      (4.4);
   5. fuse position (accuracy weighted) and 3D velocity from the radial
      velocities of several gNBs (4.5, 4.6);
   6. track: one Kalman filter per drone predicts and corrects every
      round; confirmed after 3 of 4 rounds, deleted after misses; Doppler
      aliasing of fast drones handled; stable object ID (clause 5).
8. **Report to the AF.** Confirmed tracks are converted to WGS 84 latitude,
   longitude and altitude with an uncertainty ellipsoid and a velocity
   (TS 29.572 shapes, TS 23.032), and sent in a
   `SensingServiceNotification` POST to the AF's `notifUri`, periodically
   or when an event happens (a drone enters or leaves the area, crosses the
   altitude band, the number of drones passes a threshold) (TS 29.545
   6.1.5, TS 23.137 5.4.2).
9. **End.** The AF sends DELETE; the SenF sends SENSING ABORT to each gNB
   (TS 38.483 8.3.1). The SenF may also end the service (revocation, end of
   the time window) and tell the AF with `terminationInd`; a gNB may end it
   with SENSING FAILURE INDICATION (TS 23.137 6.2.3).

## What is proven so far

- **Built and tested, steps 0 to 9.** Every step has unit tests, and the maths is checked against independent tools.
- **Two kinds of emulated gNB.** The binaries ran end to end on one host: SenF, emulated gNBs, the AF, and the TOSSI NRF and NEF. The gNBs come in two forms:
  - Level C points from an error model calibrated to the NIST paper;
  - the waveform level. Step 5 is computed: a PRS-structured sensing RS, the echoes at every resource element and antenna element, range-Doppler FFT, CFAR and angle FFT.
- **Results.** Both forms meet the TR 38.765 UAV objectives against the truth, and the SenF's reported uncertainty matches the actual errors (`evidence/ns-e2e-20261113`, `evidence/nef-e2e-20261113`, `evidence/waveform-e2e-20261113`).
- **Limit of the waveform emulation.** It uses a line-of-sight echo only, so its accuracy (centimetres) is better than a real channel will give.
- **On a real gNB's signal, in the lab core.** The same processing ran on a real OCUDU gNB's downlink over ZMQ, with emulated drone echoes and an emulated 8 × 8 array. It reported over Ns to the SenF running in the lab, to an AF directly and through the NEF (`evidence/ocudu-sensing-20261113`, `evidence/lab-20261113`).
- **Not yet done:** a real radio with real echoes and a real antenna array.
- **Provisional.** The NsAP encoding and some event names are provisional: 3GPP has not published them yet (`docs/senf-plan.md` section 10).

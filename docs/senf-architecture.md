<!--
SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
SPDX-FileCopyrightText: 2026 TOSSI Foundation
SPDX-License-Identifier: Apache-2.0
-->

# SenF software architecture

How the SenF is built. The flow is in `docs/senf-how-it-works.md`, the
formulas in `docs/senf-math.md`, the sensing inside the gNB in
`docs/gnb-sensing.md`.

## 1. Process

One binary, `senf`, with three listeners and one outgoing client set:

| Listener | Protocol | Peer |
|---|---|---|
| SBI | HTTP/2 (TLS or h2c), `nsenf-sensing/v1` | NEF, trusted AF |
| Ns | SCTP, NsAP (provisional), one association per gNB, optionally extra report associations | gNB |
| metrics/health | HTTP/1.1 `/healthz`, `/metrics` | Kubernetes |

Clients: NRF (register, heartbeat, deregister), notification targets
(`notifUri` of each subscription).

## 2. Packages

```
cmd/senf                 main: config, wiring, signals
internal/config          YAML config, validation
internal/sbi             HTTP/2 server, ProblemDetails, JSON helpers (from the LMF)
internal/nrf             NRF client (from the LMF, SenfInfo instead of lmfInfo)
internal/models          Nsenf_SensingService types (TS 29.545 v0.3.0, A.2) and the
                         TS 29.571 / 29.572 types it uses, hand written, JSON tags as in the yaml
internal/service         SenF-C: subscriptions, authorization, SenE selection,
                         NsAP control, report scheduling, notifications
internal/processing      SenF-P: rounds, geometry, clustering, association, voting,
                         fusion, hands groups to the tracker
internal/track           motion model, EKF, gating, assignment, track management
internal/cluster         DBSCAN
internal/geo             WGS 84, ECEF, ENU, angles, LCS to GCS, polygons
internal/gad             TS 23.032 binary and JSON shapes, velocity (LMF code plus binary)
internal/mat             fixed size matrices, Cholesky
internal/aper            ASN.1 aligned PER (from the LMF)
internal/nsap            provisional NsAP PDUs, encode and decode
internal/ns              SCTP endpoints, gNB associations, gNB registry
internal/expose          track to SensingResult, events, performance parameters
internal/sim             scenario, truth trajectories, Level C generation (tests and tools)
tools/fakegnb            fake gNB binary (NsAP over SCTP, internal/sim)
tools/oracle             Python scripts that make testdata with the oracles
interop/ (outside module) SenF binary with fake gNBs, NRF and NEF code
```

Dependencies inward only: `service` uses `processing`, `ns`, `expose`,
`models`; `processing` uses `track`, `cluster`, `geo`, `mat`; nothing in
the maths packages knows about HTTP, SCTP or NsAP. `processing` has no
locks: each subscription's state is owned by one goroutine.

External Go modules: Tossi-libs (openapi models for the NRF profile, the
`senf` branch), `github.com/ishidawataru/sctp` (as the TOSSI AMF),
`github.com/google/uuid`, `go.yaml.in/yaml/v4`, zap through Tossi-libs.
Nothing else.

## 3. Runtime model

```
 SCTP reader (per gNB) --NsAP PDU--> ns.Registry --report--> sub actor (per subscription)
                                         ^                       |  rounds -> processing -> track
 SBI handler --create/patch/delete--> service ------------------>|  ticks  -> expose -> notifier
                                                                  v
                                                       notifier (queue, retries)
```

- **gNB registry** (`ns`): one entry per Ns association: Global gNB ID,
  name, supported areas, TRP list (id, position, LCS orientation,
  unambiguous velocity) from Ns Setup / RAN Configuration Update merged
  with configuration (config wins for TRP data because NsAP does not carry
  it yet). Measurement IDs are allocated per gNB and map back to
  (subscription, gNB).
- **Subscription actor**: one goroutine per subscription with a channel
  of events (report, failure indication, patch, delete, tick). It owns
  the round assembler, the processing state and the tracker. No shared
  mutable state, so the maths runs without locks.
- **Round assembly**: the SenF asks every selected gNB for periodic
  reports at the same interval T_m (default 1024 ms, one of the NsAP
  values). Reports are put in rounds by gNB time stamp; SFN and slot wrap
  every 10.24 s, so the absolute time is the receive time corrected to
  the nearest instant consistent with SFN and slot (works while transport
  delay < 5 s). A round closes when all gNBs reported or at T_m + 100 ms.
- **Reporting to the AF** is decoupled from measuring: periodic reports
  at the AF interval from the current tracks; one-time requests run
  measurements until tracks are confirmed or a timeout (default 5 rounds),
  then report and abort; event mode evaluates events every round. Event
  conditions are not sent to the gNB (they are FFS in NsAP); the gNB
  measures periodically and the SenF decides.
- **Notifier**: one queue per notification target, POST with a 2 s
  timeout, three retries with backoff, then the subscription is
  terminated with cause UNSPECIFIED and logged.

## 4. State machines

Subscription: `authorized -> selecting -> measuring -> (reporting) -> terminated`.
Terminated by DELETE, time window end, max report count, revocation,
loss of all gNBs (Failure Indication or association loss) with no
replacement, or notification failure. On termination: SENSING ABORT to
each gNB, final notification with `terminationInd` when the SenF ended it.

gNB association: `connecting -> setup (Ns Setup done) -> up -> lost`.
Measurements on a lost association are failed; the subscription tries
to reselect (TS 23.137 5.2.2 allows SenE reselection).

Track: `tentative -> confirmed -> deleted` (math 5.5).

## 5. Configuration (sketch)

```yaml
nfInstanceId: <fixed uuid>
sbi: { scheme: http, bindAddr: 0.0.0.0, port: 8000, registerIPv4: senf }
nrf: { uri: http://nrf:29510, register: true }
ns:
  sctp: { bindAddr: 0.0.0.0, port: 38500, ppid: 0, streams: 4 }
  measurementIntervalMs: 1024
authorization:
  - afId: utm-1
    sensingTypes: [OBJECT_DETECTION, OBJECT_TRACKING]
    allowedAreas: [ <GeographicArea> ]
    forbiddenAreas: []
    timeWindow: { start: ..., stop: ... }
gnbs:                       # TRP data the gNB cannot send over NsAP yet
  - gnbId: { plmn: "00101", id: 411, bitLength: 22 }
    trps:
      - id: 1
        position: { lat: .., lon: .., height: .. }
        orientation: { bearing: 30, downtilt: 0, slant: 0 }
        unambiguousVelocity: 37.47
    supportedArea: <polygon>   # used when Ns Setup does not carry one
processing: { clusterScalePos: 5, clusterScaleVel: 2, gateDistance: 20, votes: 2, vmin: 0.5 }
tracking: { q: 4, qVertical: 1, confirmM: 3, confirmN: 4, deleteConfirmed: 5, deleteTentative: 2 }
exposure: { confidence: 68, defaultPerf: {...} }
```

## 6. Provisional NsAP

`asn1/nsap-draft.asn`, module `TOSSI-NsAP-Draft`, written from TS
38.483 v0.1.0 clause 9 in the NRPPa layout (NsAP-PDU CHOICE of
InitiatingMessage / SuccessfulOutcome / UnsuccessfulOutcome with
procedureCode, criticality, value; ProtocolIE-Container for message IEs;
extension markers in every SEQUENCE, CHOICE and ENUMERATED). Procedure
codes 0..7 in the order of TS 38.483 table 8.1-1 then 8.1-2. Our choices
for FFS items are marked `-- TOSSI:` in the module and listed in its
header. The `internal/nsap` Go types are written by hand for this module,
as the LMF did for NRPPa, and checked byte for byte with pycrate.

## 7. Testing layers

| Layer | What | Oracle |
|---|---|---|
| unit, maths | geo, gad, mat, cluster, track, metrics | GeographicLib, numpy, scipy, sklearn, filterpy vectors in `testdata/` |
| unit, codec | aper, nsap | pycrate vectors, random round trips, fuzzing |
| unit, service | SBI handlers, authorization, selection, scheduling | TS 29.545 tables; OpenAPI shape check |
| component | processing + track on simulated rounds | truth from `internal/sim`, TR 38.765 metrics |
| interop | binary, fake gNBs over SCTP, AF script, NRF and NEF code | truth, logs, pcaps |
| emulation | OCUDU gNB with the sensing inside it, over ZMQ: the monostatic emulator and Sionna RT echoes (`test/sionna`) | truth of the emulator or of Sionna |

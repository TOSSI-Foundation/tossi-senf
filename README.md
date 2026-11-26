<!--
SPDX-FileCopyrightText: 2026 TOSSI Foundation
SPDX-License-Identifier: Apache-2.0
-->

# TOSSI SenF

Sensing Function for TOSSI Core. It detects and tracks aerial objects (UAVs) by gNB mono-static sensing, and reports them to Application Functions.

| Interface | Specification | Here |
|---|---|---|
| Stage 2 | TS 23.137 V20.0.0 | SenF, Nsenf_SensingService, SEN1/SEN2/SEN3 |
| Nsenf_SensingService | TS 29.545 V0.3.0 | `POST/PATCH/DELETE {apiRoot}/nsenf-sensing/v1/subscriptions`, notifications |
| NRF | TS 29.510 V20.1.0 | NF type `SENF`, service `nsenf-sensing`, `senfInfo.serviceArea` |
| Ns (gNB to SenF) | TS 38.480 to 38.483 V0.1.0, TR 38.765 V20.0.0 | SCTP, NsAP; Level C sensing points |
| Shapes, uncertainty | TS 29.572, TS 23.032 | WGS 84 point, ellipse, altitude |

How it works, step by step: `docs/senf-how-it-works.md`.

## Build, test, image

Go 1.26 or later, with TOSSI Core's Tossi-libs checked out next to this repository as `../tossi-libs` (as for every TossiCore NF).

```bash
make build        # bin/senf
make test         # go test -race ./...
make lint         # golangci-lint
make image VERSION=v0.1.0   # tossi/senf:v0.1.0
make testdata     # regenerate the oracle vectors (Python venv, see docs/senf-math.md)
```

## Run

```bash
bin/senf -config config/senfcfg.yaml
```

`config/senfcfg.yaml` documents every setting. The sections:

| Section | Settings |
|---|---|
| `sbi` | address, port, scheme (http or https), the address given to the NRF, CA bundle for https clients |
| `nrf` | `register`, `uri`, heartbeat, `plmnList`, `serviceArea` (`senfInfo`) |
| `sensing` | ellipse confidence, gNB reporting interval, rounds before a one time report |
| `authorization` | per AF (TS 23.137 table 5.1.2-1): sensing types, allowed and forbidden areas, period |
| `source` | `ns` (gNBs over SCTP, port 38500) or `sim` (TR 38.765 scenario inside the SenF, for tests) |
| `processing`, `tracking` | optional overrides of `docs/senf-math.md` clauses 4 and 5 |
| `logging` | `level`: debug, info, warn or error |

**Logs** are TossiCore lines (Tossi-libs `util/logger`), the same as AMF, NRF, NEF and LMF: time (UTC), NF, category, level, message, fields; the code location from WARN up. The categories are `MAIN`, `SBI`, `NRF`, `NS`, `NSENF` (subscriptions), `NOTIFY` and `SENSING`. The sensing library inside the gNB writes the same lines with the NF `GNB` (categories `SENSING` and `NS`).

```
2026-11-26 17:00:01.676  SENF   MAIN      INFO   TossiCore SENF starting  version=0.4.0 build=bde383d go=go1.27.1 times=UTC
2026-11-26 17:00:01.691  SENF   NRF       INFO   Registered in the NRF  nf_instance=9b2b6a3e-... heartbeat_s=60
2026-11-26 17:00:01.691  SENF   MAIN      INFO   TossiCore SENF ready  took=16ms sbi=https://senf:29545 source=ns ...
2026-11-26 17:01:01.677  SENF   MAIN      INFO   TossiCore SENF status  subscriptions=1 gnbs=1 measurements=1 uptime=1m0s ...
```

`TOSSI_LOG_COLOR` (always, never) and `TOSSI_STATUS_INTERVAL` (default 1m, 0 for none) work as in the other NFs.

A gNB opens an SCTP association to the Ns port and runs Ns Setup. The SenF then uses it for every subscription whose target area meets the gNB's supported area.

On TOSSI Core the installer (`tossi-deploy`, `deps/senf`) installs it: see `MERGE.md`. `deploy/senf.yaml` is the earlier manifest for the test lab namespace (`aether-5gc`), with a ConfigMap, a Service for the SBI (h2c), a Service for Ns (SCTP), and a Deployment.

## Tools

| Command | What |
|---|---|
| `tools/fakegnb` | emulated gNBs: each one does Ns Setup and answers SENSING REQUEST with Level C points of a simulated scene (UMa aerial, TR 38.901 / TR 38.765), with `-truth` for the true trajectories. With `-waveform` the points come from the waveform emulation of `internal/radar` instead of an error model |
| `tools/radareval` | Monte Carlo of the waveform emulation: errors against the bounds, false alarm rate against the CFAR design |
| `tools/sensagent` | sensing agent next to an OCUDU gNB with a ZMQ radio: uses the gNB's real downlink samples as the sensing waveform, emulates drone echoes on them, reports over Ns (`deploy/ocudu-zmq/`) |
| `tools/af` | test AF: subscribes, prints and saves the notifications. Talks Nsenf directly, or the NEF API with `-nef` (TS 29.522 5.49) |
| `tools/simeval` | Monte Carlo of the processing chain against the TR 38.765 objectives |
| `tools/oracle` | Python generators of the test vectors (PROJ, scipy, sklearn, filterpy, pycrate) |

## Layout

| Package | What |
|---|---|
| `internal/geo`, `gad`, `mat`, `stat`, `assign`, `cluster` | WGS 84 / ECEF / ENU, TS 23.032 binary shapes, small linear algebra, chi-square, Hungarian assignment, DBSCAN |
| `internal/fusion`, `track`, `metrics` | per-round fusion of Level C points, CV Kalman tracking with M-of-N, TR 38.765 metrics |
| `internal/sim` | the evaluation scenario and error model |
| `internal/radar` | gNB side of the waveform emulation (test tool): PRS-structured sensing RS (TS 38.211), echoes at every RE and receive element (TR 38.901 7.9), range-Doppler, CFAR, angle (docs/senf-math.md 7.4 to 7.8) |
| `internal/models`, `service`, `area`, `expose`, `jsonpatch`, `auth`, `sbi` | Nsenf_SensingService |
| `internal/aper`, `nsap`, `ns`, `nssource` | APER, NsAP messages, the SCTP endpoint, the Ns measurement source |
| `internal/nrf`, `config` | NRF client, configuration |
| `asn1/nsap-draft.asn` | the provisional NsAP ASN.1 (see below) |

## Status and limits

- **Provisional NsAP.** TS 38.483 V0.1.0 has no ASN.1 yet. `asn1/nsap-draft.asn` (module `TOSSI-NsAP-Draft`) follows its message and IE tables and the agreements of TR 38.765. It is the same for both ends, the gNB and the SenF, and will change when 3GPP publishes its own. The SCTP port and PPID are not assigned yet: they are configured.
- **Provisional event names.** In TS 29.545 V0.3.0 only `TIME_REACHED` and `AERIAL_OBJECT_COUNT_EXCEEDED` are named. The other sensing events (entering or leaving the area, crossing altitudes) use provisional names.
- **Level C only.** The gNB sends sensing points. The NsAP coder also handles Level D (objects tracked by the gNB), but the processing uses only Level C.
- **Accuracy.**
  - Against both emulations, the TR 38.765 UAV objectives are met at 52 dBm: Level C points from an error model, and the waveform level.
  - The reported uncertainty matches the errors: the truth falls inside the 68 % ellipse 57 % to 72 % of the time.
  - At 37 dBm, with the error model, the false alarm rate is 4.8 to 5.6 %, at the 5 % limit.
  - The waveform emulation has a LOS echo only.
  - On a real OCUDU downlink (emulated echoes and array; SenF and NEF in the lab): 88 % of reported objects within 20 m, H p50 0.4 m with one TRP. The rest are tracks coasting while their drone flies tangentially, which one monostatic TRP cannot see (`docs/senf-math.md` 7.9).
  - On TOSSI Core with a real srsUE (registration, PDU session, 30 Mbit/s downlink): 85 % of reported objects within 20 m, H p90 2.6 m. The UE is scheduled on a part of the band that changes per slot; the radar then uses the common part (`docs/senf-math.md` 7.9).
  - Not yet measured with a real radio, real echoes and a real array.
- **TRP positions.** A gNB should give its TRP positions as the TS 38.455 9.2.49 high accuracy position, which NsAP's TRPPosition CHOICE carries. With TS 23.032 points (about 1 m steps) the SenF accounts for the quantization, but the TRP position error then dominates the accuracy.
- **TLS.** The SBI server and clients support https and h2c. On TOSSI Core (installed by `tossi-deploy`) the SenF ran over HTTPS with the core's CA, to the NRF, the NEF and the AF.

Merge into TOSSI Core: `MERGE.md`.

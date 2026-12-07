<!-- SPDX-FileCopyrightText: 2026 TOSSI Foundation -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

<p align="center">
  <img src="docs/images/tossi_logo.webp" width="96" alt="TOSSI logo">
</p>

<h1 align="center">TOSSI Core SenF</h1>

<p align="center">
  The Sensing Function of TOSSI Core: it detects and tracks aerial objects with gNB sensing and reports them to Application Functions.
</p>

<p align="center">
  <a href="https://github.com/TOSSI-Foundation/tossi-senf"><b>Source code</b></a>
  &nbsp;·&nbsp;
  <a href="https://github.com/TOSSI-Foundation/TOSSI-CORE">TOSSI Core</a>
  &nbsp;·&nbsp;
  <a href="#interfaces">Interfaces</a>
  &nbsp;·&nbsp;
  <a href="#build-from-source">Build from source</a>
</p>

## Overview

TOSSI Core SenF detects and tracks aerial objects (UAVs) by gNB mono-static sensing, and reports them to Application
Functions (AFs). It follows the 5G sensing work of 3GPP Release 20 (TS 23.137, TS 29.545, TS 38.480 to 38.483).

This repository has two parts:

- **the SenF**, a TOSSI Core network function (`cmd/senf`). In TOSSI Core it is the submodule `nfs/senf` of
  [TOSSI-CORE](https://github.com/TOSSI-Foundation/TOSSI-CORE);
- **the sensing inside the gNB**: a library that the OCUDU gNB (branch `sensing`) loads. It senses with the gNB's own
  downlink and talks Ns to the SenF (`cmd/ocudu-sensing`, [docs/gnb-sensing.md](docs/gnb-sensing.md)).

The SenF is written by the TOSSI Foundation. It is not based on an upstream network function.

## Interfaces

| Interface | Specification | Here |
|---|---|---|
| Stage 2 | TS 23.137 V20.0.0 | SenF, Nsenf_SensingService, SEN1/SEN2/SEN3 |
| Nsenf_SensingService | TS 29.545 V0.3.0 | `POST/PATCH/DELETE {apiRoot}/nsenf-sensing/v1/subscriptions`, notifications |
| NRF | TS 29.510 V20.1.0 | NF type `SENF`, service `nsenf-sensing`, `senfInfo.serviceArea` |
| Ns (gNB to SenF) | TS 38.480 to 38.483 V0.1.0, TR 38.765 V20.0.0 | SCTP, NsAP; Level C sensing points |
| Shapes, uncertainty | TS 29.572, TS 23.032 | WGS 84 point, ellipse, altitude |

| Port | Use |
|---|---|
| 8000 (TCP) | SBI, `http` or `https` (`sbi.scheme`) |
| 38500 (SCTP) | Ns from the gNBs (not assigned by 3GPP yet: configured) |

The SenF also serves its KPIs on `GET /metrics` (Prometheus text format), as the other TOSSI Core network functions do.

A gNB opens an SCTP association to the Ns port and runs Ns Setup. The SenF then uses it for every subscription whose
target area meets the gNB's supported area. AFs can subscribe directly over Nsenf, or through the TOSSI Core NEF.

[docs/senf-how-it-works.md](docs/senf-how-it-works.md) explains the flow step by step, with the 3GPP clause behind each
step. [docs/senf-math.md](docs/senf-math.md) gives every formula the code uses and its source.

## Configuration

```bash
bin/senf -config config/senfcfg.yaml
```

[config/senfcfg.yaml](config/senfcfg.yaml) documents every setting:

| Section | Settings |
|---|---|
| `sbi` | address, port, scheme (http or https), the address given to the NRF, CA bundle for https clients |
| `nrf` | `register`, `uri`, heartbeat, `plmnList`, `serviceArea` (`senfInfo`) |
| `sensing` | ellipse confidence, gNB reporting interval, rounds before a one time report |
| `authorization` | per AF (TS 23.137 table 5.1.2-1): sensing types, allowed and forbidden areas, period |
| `source` | `ns` (gNBs over SCTP) or `sim` (a TR 38.765 scenario inside the SenF, for tests) |
| `processing`, `tracking` | optional overrides of `docs/senf-math.md` clauses 4 and 5 |
| `logging` | `level`: debug, info, warn or error |

Logs are TOSSI Core lines (tossi-libs `util/logger`), the same as in the AMF, NRF, NEF and LMF. The categories are
`MAIN`, `SBI`, `NRF`, `NS`, `NSENF` (subscriptions), `NOTIFY` and `SENSING`. `TOSSI_LOG_COLOR` (always, never) and
`TOSSI_STATUS_INTERVAL` (default 1m, 0 for none) work as in the other network functions.

On TOSSI Core, `deploy/senf.yaml` holds the ConfigMap, the Service `senf` for the SBI over HTTPS, the Service
`senf-ns` for Ns over SCTP, and the Deployment. `deploy/deploy-senf.sh` issues the SenF's certificate from the core's
CA and applies them. [MERGE.md](MERGE.md) describes the merge into TOSSI Core.

## Build from source

You need Go 1.26 or later, with tossi-libs checked out next to this repository as `../tossi-libs`, as for every TOSSI
Core network function.

```bash
make build        # bin/senf
make lib          # bin/libsenf_sensing.so, the sensing library for the OCUDU gNB (cgo)
make tools        # bin/af, fakegnb, sensagent, radareval, simeval
make test         # go test -race ./...
make lint         # golangci-lint
make image VERSION=v0.1.0   # tossi/senf:v0.1.0
make testdata     # regenerate the oracle vectors (Python venv, see docs/senf-math.md)
```

`docker build --target af` builds the test AF as its own image.

### Tools

| Command | What |
|---|---|
| `tools/fakegnb` | Emulated gNBs: Ns Setup, and Level C points of a simulated scene (UMa aerial, TR 38.901 / TR 38.765) for each SENSING REQUEST. `-waveform` takes the points from the waveform emulation of `internal/radar` |
| `tools/radareval` | Monte Carlo of the waveform emulation: errors against the bounds, false alarm rate against the CFAR design |
| `tools/sensagent` | Monostatic channel emulator for a gNB over ZMQ: returns the gNB's own downlink with leakage, drone echoes (`-mono`) or Sionna RT echo paths (`-sionna`), and noise |
| `tools/sionna` | `export_paths.py`: a Sionna RT sensing run as echo paths over time, for `sensagent -sionna` |
| `tools/af` | Test AF: subscribes, prints and saves the notifications. Talks Nsenf directly, or the NEF API with `-nef` (TS 29.522) |
| `tools/simeval` | Monte Carlo of the processing chain against the TR 38.765 objectives |
| `tools/oracle` | Python generators of the test vectors |

## Status and limits

- **Provisional NsAP.** TS 38.483 V0.1.0 has no ASN.1 yet. `asn1/nsap-draft.asn` (module `TOSSI-NsAP-Draft`) follows
  its message and IE tables and the agreements of TR 38.765. Both ends (gNB and SenF) use it, and it will change when
  3GPP publishes its own. The SCTP port and PPID are not assigned yet.
- **Provisional event names.** TS 29.545 V0.3.0 names only `TIME_REACHED` and `AERIAL_OBJECT_COUNT_EXCEEDED`. The
  other sensing events (entering or leaving the area, crossing altitudes) use provisional names.
- **Level C only.** The NsAP coder also handles Level D (objects tracked by the gNB), but the processing uses only
  Level C sensing points.
- **Accuracy.** Against both emulations (error model and waveform), the TR 38.765 UAV objectives are met at 52 dBm.
  Inside the gNB with a 2 x 2 array over ZMQ, 91 % of drone CPIs were detected and 99 % of the AF's objects were within
  20 m with the TOSSI emulator; on Sionna RT echoes of a city scene, 95 % and 100 % (H p90 2.9 m). The waveform
  emulation has a LOS echo only, and sensing has not yet been measured on air with a real radio and real targets.
  Details are in [docs/senf-math.md](docs/senf-math.md) and [test/sionna/README.md](test/sionna/README.md).
- **TRP positions.** A gNB should give its TRP positions as the TS 38.455 high accuracy position. With TS 23.032
  points (about 1 m steps) the SenF accounts for the quantization, but the TRP position error then dominates.

## Project layout

```text
cmd/senf/             the SenF binary
cmd/ocudu-sensing/    C library entry points of the sensing inside the gNB
internal/             Nsenf service, NRF client, NsAP and Ns endpoint, fusion, tracking, radar, geometry
asn1/                 the provisional NsAP ASN.1
config/               sample configuration
deploy/               Kubernetes manifest and certificate script for TOSSI Core
docs/                 how it works, architecture, maths, sensing inside the gNB
tools/                emulated gNBs, channel emulator, test AF, evaluation and oracle scripts
test/sionna/          the Sionna RT test
testdata/             oracle test vectors
```

## License

Licensed under the Apache License, Version 2.0 (see [LICENSE](LICENSE)). `.golangci.yml` is derived from the SD-Core
AMF (Intel Corporation, Apache-2.0); its notice is kept in [NOTICE.txt](NOTICE.txt).

## References

| Project | Use in this repository | Licence |
|---|---|---|
| [tossi-libs](https://github.com/TOSSI-Foundation/tossi-libs) | Shared Go library of TOSSI Core (logging) | Apache-2.0 |
| [tossi-nrf](https://github.com/TOSSI-Foundation/tossi-nrf), [tossi-nef](https://github.com/TOSSI-Foundation/tossi-nef) | NRF the SenF registers with; NEF that exposes sensing to AFs | Apache-2.0 |
| [SD-Core AMF](https://github.com/omec-project/amf) | Source of `.golangci.yml` | Apache-2.0 |
| [ishidawataru/sctp](https://github.com/ishidawataru/sctp) | SCTP for Ns | Apache-2.0 |
| [go-zeromq/zmq4](https://github.com/go-zeromq/zmq4) | ZMQ in the `sensagent` channel emulator | BSD-3-Clause |
| [go-yaml v4](https://go.yaml.in/yaml/v4) | Configuration files | Apache-2.0, MIT |
| 3GPP TS 23.137 V20.0.0 | Stage 2 of 5G sensing: SenF, Nsenf_SensingService, SEN1/SEN2/SEN3, AF authorization | Specification |
| 3GPP TS 29.545 V0.3.0 | Nsenf_SensingService: subscriptions and notifications | Specification |
| 3GPP TS 38.480 to 38.483 V0.1.0 | Ns interface between gNB and SenF, NsAP (drafts) | Specification |
| 3GPP TR 38.765 V20.0.0 | Sensing levels, UAV scenario and objectives used for evaluation | Specification |
| 3GPP TR 38.901 | Channel model of the simulated scenes (UMa aerial) | Specification |
| 3GPP TS 29.510 | Network function repository services (Nnrf) | Specification |
| 3GPP TS 29.522 | Network Exposure Function northbound APIs | Specification |
| 3GPP TS 23.032 | Universal Geographical Area Description (GAD) | Specification |
| 3GPP TS 38.455 | NR Positioning Protocol A (NRPPa), TRP positions | Specification |

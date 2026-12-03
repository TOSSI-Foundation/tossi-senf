<!--
SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
SPDX-FileCopyrightText: 2026 TOSSI Foundation
SPDX-License-Identifier: Apache-2.0
-->

# Merging the SenF into TOSSI

The SenF is a new NF. Small changes in Tossi-libs, the NRF and the NEF let it register, be discovered and be reached by AFs. The sensing inside the gNB is a change to OCUDU (TOSSI-RAN) plus the library from this repository.

The patches are in `patches/` of the hand-over, one directory per repository, made with `git format-patch`. Apply them with `git am`. Each set was applied to the TOSSI-Foundation branch below on 2026-11-27, built, and its tests run.

| Repository | Base | Patches | What |
|---|---|---|---|
| `tossi-libs` | `main` at `c8d45e2` | Add SenF NF type, nsenf-sensing service and SenfInfo; Keep senfInfo in discovery profiles and in BSON; SenfInfo: the TOSSI-Foundation module path | TS 29.510 V20.1.0 NF type `SENF`, service name `nsenf-sensing`, `SenfInfo` on `NFProfile` and `NFProfileDiscovery` |
| `tossi-nrf` | `main` at `6eebf18` | Keep senfInfo of NF profiles; Test senfInfo from register to discovery; Keep senfInfo through NF profile updates; senfInfo tests: the TOSSI-Foundation Tossi-libs module path | without them the NRF drops `senfInfo`, at registration and at every heartbeat PATCH |
| `tossi-nef` | `main` at `481b64a` | Add 3gpp-sensing API relayed to the SenF; Leave 3gpp-sensing out of the NRF profile; Select the SenF by NRF discovery and service area; HTTPS to the SenF; 3gpp-sensing: structured TossiCore log lines | the AF-facing SensingService API (TS 29.522 V20.1.0 clause 5.49), relayed to Nsenf_SensingService |
| `senf` (this repository) | new | all | goes to `nfs/senf` of TOSSI-CORE |
| `TOSSI-RAN` (OCUDU) | `dev_26_10` at `073c1e279b` | lower PHY: sensing tap of TX and RX baseband; gnb: sensing section, monostatic sensing inside the gNB process; sensing: SFN 0 reference in the tap, PLMN and Ns settings to the sensing function | the sensing tap and the `sensing:` section (`docs/gnb-sensing.md`) |

## Order

1. **tossi-libs.** Apply and publish.
   - Without it, the NRF refuses a SenF registration: the NF type and ServiceName enums reject `SENF` and `nsenf-sensing`.
   - The patches only add things: an enum value each, the `SenfInfo` type, and the fields on the two profile types.
   - `SenfInfo` has its own BSON coding, which stores the TS 29.510 JSON form.
2. **tossi-nrf.** Apply on top of step 1.
   - Tests: `context/management_data_senf_test.go`, `util/senf_test.go`.
3. **tossi-nef.** Apply. It does not need steps 1 and 2 to build.
   - Add `3gpp-sensing` to `serviceList` to serve the API. Notifications from the SenF arrive on the `nnef-callback` group, which is always mounted.
   - **SenF selection** is by NRF discovery (SENF, nsenf-sensing): the instance whose `senfInfo.serviceArea` covers the AF's target area wins, and an instance without an area serves any. The answer is cached for 30 s. Optional `configuration.senfUri` (the SenF `{apiRoot}`) overrides discovery.
   - Tests: `internal/sbi/processor/sensing_test.go`, `sensing_discovery_test.go`, `pkg/factory/config_sensing_test.go`.
4. **SenF.** Add as `nfs/senf`, and add `./nfs/senf` to TOSSI-CORE's `go.work`.
   - Like the other NFs, `go.mod` replaces Tossi-libs with the sibling `../tossi-libs`. TOSSI-CORE's `go.work` replaces it with `libs/tossi-libs`.
   - It uses only Tossi-libs `util/logger`, which `main` already has: its log lines are TossiCore lines (NF `SENF`).
   - Image: `make image VERSION=<tag>`, which passes `../tossi-libs` as the build context `tossilibs`.
   - The Go module path is still `github.com/TOSSI-Foundation/tossi-senf`. Rename it to the TOSSI-Foundation path when it moves (one `sed` over the imports).
5. **TOSSI-RAN.** Apply on `dev_26_10`, build `gnb`, and add the library (`make lib` here, `bin/libsenf_sensing.so`) to the gNB image: see `test/sionna/Dockerfile.gnb`.
   - With `sensing.enabled: false` (the default), nothing is loaded and the gNB is unchanged.
6. **Installer.** `deploy/senf.yaml` and `deploy/deploy-senf.sh` install the SenF into a running TOSSI Core (below).
   - They were also an installer step (`deps/senf`, with `--no-senf` and `senf.enabled`) on an older TOSSI-DEPLOY `main`. Today's TOSSI-DEPLOY deploys through the NMS, so the step must be added the new way. Those installer patches are in `patches/tossi-deploy` for reference; they no longer apply.

## Deployment

- **`deploy/deploy-senf.sh`** (`IMAGE=docker.io/tossi/senf:<tag>`). It:
  - issues the SenF's TLS certificate from the core's CA (`5g-control-plane-ca-private`);
  - applies `deploy/senf.yaml`: the ConfigMap (HTTPS on 29545, NRF registration, `plmnList`, `serviceArea`, the authorized AFs), Service `senf` for the SBI, Service `senf-ns` for Ns (SCTP 38500), and the Deployment;
  - gives `senf-ns` the AMF's externalIPs, so gNBs reach Ns at the node address as they reach N2;
  - waits for `TossiCore SENF ready`.
- **Deployment data.** The service area and the AF list (TS 23.137 table 5.1.2-1) are per deployment: edit `senf.yaml`. The example covers two test areas (Berlin and New Delhi).
- **NRF registration.** With the NRF of step 2, `nrf.register: true`. The SenF then registers as `SENF` with `plmnList` and `senfInfo.serviceArea`. An NRF that does not know `SENF` needs `register: false`; the NEF then uses `senfUri` (TS 23.137 5.2.1 allows local configuration).
- **gNBs.**
  - The OCUDU gNB with `sensing.senf_addr` set to the `senf-ns` address.
  - Through a NAT, such as a Kubernetes Service, the gNB binds its SCTP association to one local address (`sensing.bind_addr`). SCTP multihoming otherwise offers paths the NAT does not translate, and the association is reset.
  - 3GPP has not assigned the SCTP port or the PPID yet. Both ends configure them; the defaults are 38500 and PPID 0.

## Notes for the NEF (not changed here)

- **A sample `nefcfg.yaml` that lists `nnef-oam` and `nnef-callback`** as services cannot register with the NRF. The NEF puts every listed service into its NRF profile, and the Tossi-libs ServiceName enum refuses those two names (TS 29.510 itself allows any string).
- **Every NEF HTTP/2 connection closes after one request.** `httpwrapper.NewHttp2Server` sets `IdleTimeout: 1 ms`. It works, but every request pays for a new TCP connection.

## What was verified

- **Unit tests** pass in every repository; the SenF's pass with the race detector.
- **Maths and codecs** against independent implementations:
  - PROJ for geodesy;
  - Wireshark and the TS 23.032 tables for GAD;
  - scipy, sklearn and filterpy for statistics, clustering and filtering;
  - numpy for the radar's successive cancellation;
  - pycrate for NsAP, byte for byte, with random round trips and fuzzing.
- **On TOSSI Core** (installer, all SBI over HTTPS):
  - the SenF registers with the NRF, and the NEF finds it by discovery and service area;
  - every Nsenf and 3gpp-sensing procedure, including the error causes and DELETE;
  - simulated gNBs over SCTP: 69 of 69 objects within 20 m;
  - a second SenF with another service area, and deregistration.
- **Sensing inside the OCUDU gNB**, 2 × 2 array, over ZMQ, reporting through the NEF to an AF:
  - emulated echoes: 91 % of drone-CPIs detected, 99 % of objects within 20 m;
  - Sionna RT echoes of a city scene: 95 % and 100 %, H p90 2.9 m;
  - a blind scene: 86 % (`test/sionna/README.md`);
  - receive only on a USRP N310, real time with the gNB pinned to its cores.
- **Not done yet:** on air, with a real radio and real targets.

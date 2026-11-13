<!--
SPDX-FileCopyrightText: 2026 TOSSI Foundation
SPDX-License-Identifier: Apache-2.0
-->

# Merging the SenF into TOSSI Core

Four repositories take part. The SenF is a new NF. The other three are small changes on top of the TOSSI Core branches. None of them depends on the LMF work: they do not touch the same files, and they merge in either order with it.

| Repository | Branch | Base in TOSSI Core | Commits | What |
|---|---|---|---|---|
| `senf` (new, module `github.com/Shiva-Marshall/tossi-senf`) | `main` | none | all | the SenF; goes to `nfs/senf` |
| `Tossi-libs` | `senf` | `main` at `3d05602` | `3626860` Add SenF NF type, nsenf-sensing service and SenfInfo; `4f1b936` Keep senfInfo in discovery profiles and in BSON | TS 29.510 V20.1.0 NF type `SENF`, service name `nsenf-sensing`, `SenfInfo` on `NFProfile` and `NFProfileDiscovery` |
| `nfs/nrf` | `senf` | `tossi` at `16d74f4` | `0f72580` Keep senfInfo of NF profiles; `32bd980` Test senfInfo from register to discovery | the NRF dropped `senfInfo`; tests from NFRegister to the NFDiscover answer |
| `nfs/nef` | `senf` | `tossi` at `b6d3638` | `0f9f335` Add 3gpp-sensing API relayed to the SenF; `543145e` Leave 3gpp-sensing out of the NRF profile; `a0185e5` Lab manifest for the NEF with 3gpp-sensing | the AF-facing SensingService API (TS 29.522 V20.1.0 clause 5.49), relayed to Nsenf_SensingService |

## Order

1. **Tossi-libs.** Merge `senf` into `main` and publish it.
   - Without it, the NRF refuses a SenF registration: the NF type and ServiceName enums reject `SENF` and `nsenf-sensing` when decoding.
   - The two commits only add things: an enum value each, the `SenfInfo` type, and the fields on the two profile types.
   - `SenfInfo` has its own BSON coding. It stores the TS 29.510 JSON form, so a stored profile reads back as JSON.
2. **NRF.** Merge `senf` into `tossi`, and bump Tossi-libs to the version of step 1.
   - The tests are in `context/management_data_senf_test.go`.
3. **NEF.** Merge `senf` into `tossi`.
   - It does not use Tossi-libs, so this step does not depend on 1 and 2.
   - New configuration: `configuration.senfUri`, the SenF `{apiRoot}`. Add `3gpp-sensing` to `serviceList` to serve the API. Notifications from the SenF arrive on the `nnef-callback` group, which is always mounted.
   - Tests: `internal/sbi/processor/sensing_test.go` and `pkg/factory/config_sensing_test.go`.
4. **SenF.** Add as `nfs/senf`, on branch `tossi` like the others. It depends on no TOSSI Core module.
   - Image: `make image VERSION=<tag>`.

Checked on 2026-11-13. Each bundle in the hand-over:

- applied to a fresh clone of the TOSSI Core branch named above;
- merged without conflicts;
- built and passed its tests. The NRF was tested against the merged Tossi-libs.

If the TOSSI Core branches have moved on since these bases, rebase onto them. The changes touch no upstream files beyond those listed in each commit.

## Deployment

- **SenF manifest.** `deploy/senf.yaml` is the manifest for the test lab (namespace `aether-5gc`): ConfigMap, a Service for the SBI (h2c, 8000), a Service for Ns (SCTP, 38500), and a Deployment.
  - TOSSI Core needs a chart or values in `tossi-deploy`, like the other NFs.
  - Ns is SCTP from the gNBs. Their network must reach that Service, as it reaches the AMF's N2.
- **NRF registration.**
  - With the TOSSI NRF of step 2, set `nrf.register: true`. The SenF then registers as `SENF` with `plmnList` and `senfInfo.serviceArea`, and consumers can discover it.
  - The stock SD-Core NRF does not know `SENF`. With it, keep `register: false`; the NEF and AFs then use the configured address (TS 23.137 5.2.1 allows local configuration).
- **gNBs.**
  - Each gNB needs the SenF's Ns address and port, and must speak the provisional NsAP (`asn1/nsap-draft.asn`).
  - Through a NAT, such as a Kubernetes Service, the gNB side must bind its SCTP association to one local address. SCTP multihoming otherwise offers paths the NAT does not translate, and the association is reset.
  - It should give its TRP positions as the TS 38.455 9.2.49 high accuracy position. The TS 23.032 point (about 1 m steps) also works, but its quantization then dominates the accuracy.
  - 3GPP has not yet assigned the SCTP port or the PPID. Both ends configure them; the defaults are 38500 and PPID 0.
- **Authorization.** The SenF's `authorization.afs` list is operator data (TS 23.137 table 5.1.2-1). Fill it per deployment.

## Notes for the NEF owners (not changed here)

- **The sample config cannot register with the NRF.** The sample `config/nefcfg.yaml` lists `nnef-oam` and `nnef-callback` as services. The NEF puts every listed service into its NRF profile, and the Tossi-libs ServiceName enum refuses those two names, so the NRF answers 400 and the NEF never registers.
  - The deployed `nef.yaml` lists only valid names.
  - TS 29.510 allows any string as a ServiceName. The enum is stricter than the specification.
- **Every NEF connection closes after one request.** The NEF closes each HTTP/2 connection after one request: `free5gc/util` `httpwrapper.NewHttp2Server` sets `IdleTimeout: 1 ms` (an upstream TODO). It works, but every request pays for a new TCP connection.

## What was verified

- **Unit tests.** Unit and integration tests pass in each repository, and lint is clean on all new code. The SenF tests also pass with the race detector.
- **Maths.** Every package is checked against an independent implementation:
  - PROJ for geodesy;
  - Wireshark and the TS 23.032 tables for GAD;
  - scipy, sklearn and filterpy for statistics, clustering and filtering;
  - the RFC 6902 examples for JSON Patch.
- **NsAP.** All messages are byte for byte equal to pycrate, and random PDUs round trip. Decoder fuzzing found three faults; all were fixed.
- **End to end on one host.** All on loopback, nothing in the lab:
  - SenF with 7 emulated gNBs over SCTP, and the AF directly: 64 of 64 objects within 20 m of the truth, H90 1.47 m.
  - AF through the NEF, with the TOSSI NRF and NEF and the SenF registered and discovered: 62 of 62, H90 0.99 m.
  - Waveform-level gNBs (21 TRPs, `fakegnb -waveform`): 164 of 164, H90 0.05 m with a LOS-only echo.
  - In all three runs the truth falls inside the reported 68 % ellipse 57 % to 72 % of the time.
- **In the lab** (namespace `aether-5gc`, 2026-11-13). The SenF (`deploy/senf.yaml`) and the NEF (nef branch `senf`, `deploy/nef-sensing-lab.yaml`) ran as additive Deployments:
  - emulated gNBs over SCTP through the Service: 70 of 70 objects within 20 m;
  - every Nsenf and 3gpp-sensing procedure, including the error causes and DELETE;
  - a real OCUDU gNB's downlink as the sensing waveform (`tools/sensagent`, `deploy/ocudu-zmq/`), reported over Ns and delivered to the AF directly and through the NEF: 88 % of objects within 20 m with one TRP.
  - The TR 38.765 UAV objectives (table 4.2-1) are 10 m horizontal, 10 m vertical and 5 m/s velocity, at 90 %.
- **Not done yet:**
  - a gNB doing the radar processing on real waveforms;
  - a run in the lab core.

<!--
SPDX-FileCopyrightText: 2026 TOSSI Foundation
SPDX-License-Identifier: Apache-2.0
-->

# Merging the SenF into TOSSI Core

Five repositories take part. The SenF is a new NF. Tossi-libs, the NRF and the NEF have small changes on top of the TOSSI Core branches, and the installer (`tossi-deploy`) installs it all. None of them depends on the LMF work: they do not touch the same files, and they merge in either order with it.

| Repository | Branch | Base in TOSSI Core | Commits | What |
|---|---|---|---|---|
| `senf` (new, module `github.com/Shiva-Marshall/tossi-senf`) | `main` | none | all | the SenF; goes to `nfs/senf` |
| `tossi-libs` | `senf` | `main` at `c8d45e2` | `1af8593` Add SenF NF type, nsenf-sensing service and SenfInfo; `4578c8d` Keep senfInfo in discovery profiles and in BSON; `1fe34bd` SenfInfo: the TOSSI-Foundation module path | TS 29.510 V20.1.0 NF type `SENF`, service name `nsenf-sensing`, `SenfInfo` on `NFProfile` and `NFProfileDiscovery` |
| `nfs/nrf` | `senf` | `tossi` at `16d74f4` | `0f72580` Keep senfInfo of NF profiles; `32bd980` Test senfInfo from register to discovery; `29741a1` Keep senfInfo through NF profile updates | the NRF dropped `senfInfo`, at registration and again at every heartbeat PATCH; tests from NFRegister to the NFDiscover answer |
| `nfs/nef` | `senf` | `tossi` at `b6d3638` | `0f9f335` Add 3gpp-sensing API relayed to the SenF; `543145e` Leave 3gpp-sensing out of the NRF profile; `a0185e5` Lab manifest for the NEF with 3gpp-sensing; `250cb78` Select the SenF by NRF discovery and service area; HTTPS to the SenF | the AF-facing SensingService API (TS 29.522 V20.1.0 clause 5.49), relayed to Nsenf_SensingService |
| `tossi-deploy` | `senf` | `main` at `9264b18` | `3f01c0d` Install the SenF; NRF and NEF builds with sensing; `7724f8c` Label the node and load ip_vs on an existing RKE2; `f6580d4` NRF build keeping senfInfo through updates; `397a5d6` SenF Ns on the node address, as the AMF N2 | the SenF as an installer step (`deps/senf`, `--no-senf`, `senf.enabled`), the NRF and NEF images, `3gpp-sensing` in the NEF's service list |

## Order

1. **Tossi-libs.** Merge `senf` into `main` and publish it.
   - Without it, the NRF refuses a SenF registration: the NF type and ServiceName enums reject `SENF` and `nsenf-sensing` when decoding.
   - The two commits only add things: an enum value each, the `SenfInfo` type, and the fields on the two profile types.
   - `SenfInfo` has its own BSON coding. It stores the TS 29.510 JSON form, so a stored profile reads back as JSON.
2. **NRF.** Merge `senf` into `tossi`, and bump Tossi-libs to the version of step 1.
   - The tests are in `context/management_data_senf_test.go` and `util/senf_test.go` (the heartbeat path).
3. **NEF.** Merge `senf` into `tossi`.
   - It does not use Tossi-libs, so this step does not depend on 1 and 2.
   - Add `3gpp-sensing` to `serviceList` to serve the API. Notifications from the SenF arrive on the `nnef-callback` group, which is always mounted.
   - SenF selection: by NRF discovery (SENF, nsenf-sensing), taking the instance whose `senfInfo.serviceArea` covers the AF's target area; an instance without an area serves any. The answer is cached 30 s. Optional `configuration.senfUri` (the SenF `{apiRoot}`) overrides discovery.
   - Tests: `internal/sbi/processor/sensing_test.go`, `sensing_discovery_test.go` and `pkg/factory/config_sensing_test.go`.
4. **SenF.** Add as `nfs/senf`, on branch `tossi` like the others, and `./nfs/senf` to TOSSI-CORE's `go.work`.
   - It uses Tossi-libs `util/logger` only (its log lines are TossiCore lines, as every NF's; that package is in `main`, so this step does not wait for step 1). Like the other NFs, `go.mod` replaces Tossi-libs with the sibling repo `../tossi-libs`; TOSSI-CORE's `go.work` replaces it with `libs/tossi-libs`.
   - Image: `make image VERSION=<tag>` (passes `../tossi-libs` as the build context `tossilibs`, and the version and commit for the `TossiCore SENF starting` line).
5. **tossi-deploy.** Merge `senf` into `main` after the images of steps 2 to 4 are published.
   - `release.yaml` names images built locally on the test host (`tossi/nrf:3.1.3-senf-29741a1`, `tossi/nef:1.2.5-senf-250cb78`, `tossi/senf:0.3.0-eba4751`), not pushed to any registry. Replace them with the published tags.

Checked on 2026-11-14. Each bundle in the hand-over:

- applied to a fresh clone of the TOSSI Core branch named above;
- merged without conflicts;
- built and passed its tests. The NRF was tested against the merged Tossi-libs.

If the TOSSI Core branches have moved on since these bases, rebase onto them. The changes touch no upstream files beyond those listed in each commit.

## Deployment

- **With the installer.** `./tossi install` (tossi-deploy branch `senf`) installs the SenF after the core; `--no-senf` or `senf.enabled: false` leaves it out. `deps/senf/files/deploy-senf.sh`:
  - issues the SenF's TLS certificate from the core's CA (`5g-control-plane-ca-private`);
  - applies `deps/senf/files/senf.yaml`: ConfigMap (HTTPS on 29545, NRF registration, `plmnList`, `serviceArea`, the authorized AFs), Service `senf` for the SBI, Service `senf-ns` for Ns (SCTP 38500) and the Deployment;
  - gives `senf-ns` the AMF's externalIPs, so the gNBs reach Ns at the node address as they reach N2. SCTP from a macvlan container to a ClusterIP did not come up.
  - The service area and the AF list are deployment data; edit `senf.yaml` before installing.
- **Lab manifest.** `deploy/senf.yaml` is the earlier manifest for the test lab (namespace `aether-5gc`, h2c).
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
- **TOSSI Core installed by the installer** (namespace `tossi-core`, 2026-11-14, all SBI over HTTPS; evidence in `evidence/tossi-core-20261114/README.md` of the workspace):
  - TOSSI CORE VERIFY: PASS; the installer's gnbsim test: 5 of 5 UEs pass;
  - the SenF registers with the NRF and the NEF finds it by discovery; emulated gNBs over SCTP: 69 of 69 objects within 20 m;
  - every Nsenf and 3gpp-sensing procedure, including the error causes and DELETE;
  - a real OCUDU gNB and srsUE on the TOSSI AMF, SMF and UPF (registration, PDU session, ping and a 30 Mbit/s downlink), the downlink used as the sensing waveform: 87 of 102 objects within 20 m (85.3 %), H p90 2.6 m, V p90 0.75 m;
  - a second SenF with another service area: the NEF selects by area; NFDeregister on removal and on restart, and registration again.
- **Not done yet:**
  - a gNB doing the radar processing on real waveforms (the agent emulates the gNB's sensing; OCUDU has none);
  - a real radio, real echoes and a real array.

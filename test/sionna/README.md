<!--
SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
SPDX-FileCopyrightText: 2026 TOSSI Foundation
SPDX-License-Identifier: Apache-2.0
-->

# Sensing on Sionna RT echoes

This test runs the whole sensing chain on ray-traced echoes from a city scene:

> gNB with the sensing inside it → Ns → SenF → NEF → AF

Only the radio and the air are simulated. The gNB, the sensing code, Ns and the core are the same as with a real radio.

## 1. Why Sionna

The chain has three stages, and a test changes only the first one:

1. **Something produces the received signal:** the radio and the air.
2. **The OCUDU gNB.** Its lower PHY copies what it sent and what it received. The sensing inside the gNB turns that into Level C points: range, radial speed, direction (`docs/gnb-sensing.md`).
3. **The 5G core.** The points go over Ns to the SenF, which tracks them and exposes objects through the NEF to the AF.

Our own emulator (`tools/sensagent -mono`) was written to test the chain, not to be realistic: point targets in empty space, 300 to 600 m away, no buildings, no multipath.

**Sionna RT** (NVIDIA's ray tracer, used here through the tossi-isac-sim tool) computes, in a 3D city scene, every path from the gNB to a target and back: line of sight, reflections off walls, and diffraction over edges. Each path has its delay, its gain (with the TR 38.901 UAV radar cross-section and the antenna patterns), its Doppler and its direction.

## 2. How it works

```
Once, on a machine with Sionna RT (GPU)
  tossi-isac-sim sense.py: a monostatic sensing run of the scene with the drones (targets-*.json)
  tools/sionna/export_paths.py: for every 5 ms of the flight, each drone's echo paths
      (delay, gain, Doppler, arrival direction) and its true position   -> paths-*.json(.gz)

During the run (run.sh)
  OCUDU gNB, sensing inside ── transmits its downlink over ZMQ (instead of an antenna)
        │                                 ▲
        v                                 │ received samples on 4 RX ports
  sensagent -mono -sionna: on each RX element, the gNB's own samples
        - through the TX to RX coupling (from the panels: -71.9 dB)
        - through every echo path, delayed, scaled and Doppler shifted per sample,
          with the element's phase for the arrival direction (2 x 2 array)
        - plus the static scene echoes and thermal noise
  gNB sensing -> Level C points -> Ns -> SenF -> NEF -> AF
  scoring: the detections and the AF's objects against the true drone positions
```

The emulator applies the paths and not channel taps. Taps are snapshots: between two of them the Doppler phase stands still, which a radar sees as false speeds.

## 3. Scenes

| | Development scene (`dev`) | Blind scene (`blind`) |
|---|---|---|
| Scene | New Delhi, 490 × 313 m, 15 buildings | New Delhi, 522 × 364 m, 34 buildings |
| gNB | 25 m above ground, facing north | 12 m above ground, facing north |
| Drones | 3 TR 38.901 `uav-large` (`targets-dev.json`): D1 crosses west to east 120 m out at 70 m height, 10 m/s; D2 flies straight in from 150 m to 40 m at 90 m, 8 m/s; D3 flies diagonally at 50 m, 12 m/s | 5 drones (3 `uav-large`, 2 `uav-small`) from a seeded rule fixed before any result (`targets-blind.json`, seed 2026): 40 to 170 m out, 30 to 120 m high, 5 to 15 m/s; four lie close together at 127 to 154 m |
| Echo path gain | −127 to −146 dB | −123 to −152 dB |

Both scenes use 3.75 GHz, 51 PRB at 30 kHz (the gNB's own cell), and 30 traced frames (15 s, looped).

The development scene was used while the sensing was being fixed. The blind scene was used only afterwards.

## 4. Run it

You need:
- a running TOSSI Core with the SenF (`deploy/`) and an NEF with the `3gpp-sensing` API;
- Docker, with a macvlan network on which the gNB reaches the AMF;
- the gNB image: the OCUDU branch `sensing` `gnb` binary plus `make lib`, built with `Dockerfile.gnb`;
- `make tools` (for `bin/sensagent` and `bin/af`).

The SenF's service area and the AF's allowed areas in `deploy/senf.yaml` must cover the scene. The NEF selects the SenF by its registered service area (TS 23.137 5.2.1). The example configuration already has the New Delhi area.

```bash
make lib tools
GNB_IMG=ocudu/ocudu:sensing GNB_ADDR=172.20.0.30 SCENE=dev   TXDBM=43 test/sionna/run.sh
GNB_IMG=ocudu/ocudu:sensing GNB_ADDR=172.20.0.30 SCENE=blind TXDBM=43 test/sionna/run.sh
```

`run.sh` finds the AMF, the SenF's Ns address and the NEF with `kubectl`. It runs the gNB and the emulator for `SECS` (default 230 s), subscribes a test AF periodically (every 2 s, 40 reports), and prints the scores. Its outputs go to `test/sionna/out/<scene>/`.

**Scores:**
- **`score-mono.py`:** the gNB's detections per CPI against the truth. A drone counts as detected when a detection is within 10 m in range and 2.5 m/s in radial speed (arguments 4 and 5 change this).
- **`score-af.py`:** the AF's objects against the drones (within 20 m; horizontal and vertical error).

**New paths** from another scene or other drones: run tossi-isac-sim's `sense.py` with `--freq-hz 3.75e9 --prb 51 --scs 30000 --array-rows 1 --array-cols 1 --movers none --no-bistatic`, then:

```bash
python3 tools/sionna/export_paths.py --sense sense.json --isac-live <dir of isac_live_channel.py> --out paths.json
```

Set the gNB position in `run.sh` to the receive panel's position, which `export_paths.py` writes.

## 5. What the first run found

The first runs used the sensing as it was then. Every measurement of a detected drone was accurate: about 0.5 m and 0.5° against the truth. But there were many false detections, and the crossing drone was missed:

| TX power | Detected | False detections | AF objects within 20 m |
|---|---|---|---|
| 43 dBm | 32.5 % | 979 (13 per CPI) | 12.5 % |
| 23 dBm | 35.9 % | 122 | 79.4 % |

The CPIs the gNB processed were recorded and replayed offline through the same code. That analysis found three causes:

1. **Symbol timing.** The sensing estimated the OFDM symbol boundaries from the cyclic prefixes. In 2 of 3 CPIs that estimate was off by whole symbols. The TX to RX leakage, 58 dB above the drones, then no longer cancelled, and spread over every range and speed.
   - **Fix:** the gNB publishes its SFN 0 time in the tap, and the sensing uses the gNB's exact symbol grid.
2. **Range sidelobes of strong, close targets.** The scheduler changes the allocation from slot to slot, and reference signals sit on every 4th subcarrier. So the set of resource elements usable over a whole CPI is comb-like. Its range response has sidelobes only 7 to 9 dB down. A drone 83 m away, about 11 dB over the noise per sample, therefore showed copies of itself every 150 m or so. Our emulator never showed this: its drones were far and weak.
3. **TDD ghosts of slow targets.** DDDSU stops transmitting every 2.5 ms, which gives every target a copy ±16 m/s away, only about 3 dB weaker. A drone crossing in front has a radial speed near zero, and the static removal takes most of its true peak. Its ghost then became the strongest peak: the right range and direction, but the wrong speed.

**Fix for 2 and 3:** successive cancellation with the exact response of a target through the processing, for the CPI's own resource element mask. It includes an ML test against the TDD ghost hypotheses, and Gauss-Newton refinement of the position (see `docs/gnb-sensing.md`, "One CPI"). Two checks back it:
- `internal/radar/clean_test.go` checks the computed response against the brute-force pipeline, to 10⁻⁵.
- The numpy oracle (`tools/oracle/clean_vectors.py`) checks it from the definition of the map: two targets of known position are recovered to 0.002 bins, and the residual equals the noise.

## 6. Results

The full chain, live (development scene with the fix; detection tolerance 10 m / 2.5 m/s):

| Scene | TX power | Detected | False detections | AF objects within 20 m | AF horizontal error p50 / p90 |
|---|---|---|---|---|---|
| dev | 43 dBm | 95.4 % | 64 (0.9 per CPI) | 100 % | 0.86 / 2.94 m |
| dev | 23 dBm | 85.5 % | 10 | 100 % | 1.36 / 3.75 m |
| blind | 43 dBm | 85.9 % (two runs) | | 76 to 88 % | p90 21 to 25 m |
| blind | 23 dBm | 63.6 % | | 100 % | p90 7.1 m |
| own emulator | 46 dBm | 91.0 % | 4 to 6 | 99.1 % | 3.2 to 5.1 / 10.2 to 11.0 m |

Repeated with `run.sh` on TOSSI-RAN `dev_26_10` plus the sensing patches (dev, 43 dBm): 95.1 % detected, 100 % of the AF's objects within 20 m, horizontal p90 2.79 m.

All runs were healthy: gNB exit code 0, no late slots, no lost tap data, and the SFN check correct (the uplink slots 4, 9, 14 and 19 carried no downlink).

**Reading the results:**
- **The crossing drone** of the development scene is now found in 89 % of the CPIs at 43 dBm, at its true speed.
- **The blind scene is harder.** Most large angle errors (20 of 25 over 10°) come from drones sharing a range-Doppler cell, which one detection with 20 MHz and 4 elements cannot separate.
- **The headline rate depends on the tolerance.** At strict, medium and loose tolerances, the blind scene gives 40 %, 59 % and 84 %, and the development scene 73.6 %, 90.8 % and 94.3 %.
- **The residual guard κ** (0.15 to 0.35) barely changes detection.
- **Compute:** a CPI takes about 0.87 s with 3 drones, and 1.34 to 1.43 s with 5.

## 7. Not covered

- **Real hardware:** leakage, the channel phases and timing of a real radio.
- **Rotor micro-Doppler:** Sionna RT models rigid motion only.
- **Background movers** (pedestrians, cars): the runs used `--movers none`.

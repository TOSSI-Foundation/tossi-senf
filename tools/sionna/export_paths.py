#!/usr/bin/env python3
# SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0
"""export_paths.py - a Sionna RT sensing run as echo paths over time, for the
monostatic channel emulator (sensagent -mono -sionna).

The sensing run (sense.py of tossi-isac-sim, a monostatic pair) holds per
traced frame every target's echo paths (delay, path gain, Doppler, the path's
vertices). Its live channel streamer (isac_live_channel.py, Timeline) moves
them between frames along each target's route. This script samples that same
timeline every --dt seconds and writes, per step and target:

  * the target's truth: position (scene ENU), range, radial velocity;
  * its strongest echo paths: delay now, path gain (dB, TX and RX element
    patterns and the target's RCS included), Doppler, and the arrival
    direction at the receive panel (unit vector, scene ENU). For a
    line-of-sight path the direction is taken from the target's position
    now; for the others from the traced path's last leg.

plus the run's carrier, the TX to RX coupling (dB), the receive panel's
position, the scene origin and the static scene echoes (clutter).

The emulator applies every path to the gNB's own transmitted samples with
its exact delay and Doppler, per sample, and with each receive element's
phase for the arrival direction. Taps (what the DU's Sionna driver takes)
are not used: snapshots hold the Doppler phase constant between them, which
a radar sees as false velocities.

Run with the Python that has numpy, from anywhere:
  python3 export_paths.py --sense sense.json --isac-live <dir of isac_live_channel.py> --out paths.json
"""
import argparse
import json
import math
import sys

import numpy as np

C = 299_792_458.0


def unit(v):
    v = np.asarray(v, dtype=float)
    n = float(np.linalg.norm(v))
    return (v / n).tolist() if n > 0 else [0.0, 0.0, 0.0]


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--sense", required=True, help="the sensing run (sense.py --out)")
    ap.add_argument("--isac-live", required=True, help="directory of isac_live_channel.py (its Timeline is used)")
    ap.add_argument("--out", required=True)
    ap.add_argument("--dt", type=float, default=0.005, help="step, s")
    ap.add_argument("--duration", type=float, default=0.0, help="seconds to export (0: the run's timeline once)")
    ap.add_argument("--max-paths", type=int, default=4, help="echo paths per target (strongest first), as the streamer")
    ap.add_argument("--energy", type=float, default=0.95, help="...or fewer, once they carry this share of the energy")
    ap.add_argument("--static-max", type=int, default=16, help="static scene echoes kept (strongest first)")
    ap.add_argument("--static-range-m", type=float, default=416.0)
    a = ap.parse_args()

    sys.path.insert(0, a.isac_live)
    import isac_live_channel as ilc

    d = json.load(open(a.sense))
    cfg = d["config"]
    pair = ilc.pick_pair(d, None)
    fc = float(cfg["carrier_hz"])
    tl = ilc.Timeline(pair, float(cfg.get("frame_interval_s") or 0.0), fc, a.max_paths, a.energy, sense=d, replay="loop")

    # the receive panel: where every monostatic echo path ends
    rx = None
    for f in pair["frames"]:
        for tr in f["truth"]:
            for p in ((tr.get("echo") or {}).get("paths") or []):
                if p.get("points"):
                    rx = np.asarray(p["points"][-1], dtype=float)
                    tx = np.asarray(p["points"][0], dtype=float)
                    break
            if rx is not None:
                break
        if rx is not None:
            break
    if rx is None:
        raise SystemExit("no echo path with vertices in this run")

    duration = a.duration or tl.duration
    steps = []
    n = int(round(duration / a.dt))
    for i in range(n):
        t = i * a.dt
        st = tl.at(t)
        tg = []
        for x in st["targets"]:
            enu = x.get("enu_m")
            paths = []
            for k, p in enumerate(x["paths"]):
                pts = p.get("points") or []
                if p.get("kind") == "line of sight" and enu is not None:
                    arr = unit(np.asarray(enu, dtype=float) - rx)
                elif len(pts) >= 2:
                    arr = unit(np.asarray(pts[-2], dtype=float) - np.asarray(pts[-1], dtype=float))
                else:
                    continue
                paths.append({"k": k, "delay_s": p["delay_now_s"], "gain_db": p["gain_db"],
                              "doppler_hz": p.get("doppler_hz") or 0.0, "arrival": [round(v, 6) for v in arr],
                              "kind": p.get("kind")})
            tg.append({"name": x["name"], "enu_m": enu, "range_m": x.get("range_m"),
                       "vr_mps": x.get("velocity_mps"), "frame": st["frame"], "paths": paths})
        steps.append({"t": round(t, 6), "targets": tg})

    statics = []
    near = [q for q in ((pair.get("clutter") or {}).get("static_paths") or [])
            if C * q["delay_s"] / 2.0 <= a.static_range_m]
    for q in sorted(near, key=lambda q: -q["gain_db"])[:a.static_max]:
        pts = q.get("points") or []
        arr = unit(np.asarray(pts[-2], dtype=float) - np.asarray(pts[-1], dtype=float)) if len(pts) >= 2 else [0.0, 1.0, 0.0]
        statics.append({"delay_s": q["delay_s"], "gain_db": q["gain_db"], "arrival": [round(v, 6) for v in arr]})

    out = {
        "source": "Sionna RT sensing run (tossi-isac-sim sense.py), timeline of isac_live_channel.py",
        "carrier_hz": fc, "prb": cfg.get("prb"), "scs_hz": cfg.get("scs_hz"), "panel": cfg.get("panel"),
        "coupling_db": float((pair.get("leakage") or {}).get("coupling_db")),
        "origin_lonlat": d.get("origin_lonlat"), "rx_enu_m": rx.tolist(), "tx_enu_m": tx.tolist(),
        "dt_s": a.dt, "duration_s": duration, "frames": len(pair["frames"]),
        "frame_interval_s": cfg.get("frame_interval_s"),
        "notes": [str(x) for x in (d.get("notes") or [])][:3],
        "statics": statics, "steps": steps,
    }
    json.dump(out, open(a.out, "w"), separators=(",", ":"))
    npaths = [len(t["paths"]) for s in steps for t in s["targets"]]
    print(f"wrote {a.out}: {len(steps)} steps of {a.dt} s ({duration:.1f} s), {len(steps[0]['targets'])} targets, "
          f"paths per target mean {np.mean(npaths):.1f} max {max(npaths)}, {len(statics)} static echoes, "
          f"coupling {out['coupling_db']:.1f} dB, receive panel at {np.round(rx, 2).tolist()}")


if __name__ == "__main__":
    main()

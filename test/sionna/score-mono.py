# SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0
#
# Scores the gNB sensing's detections (dets.jsonl, gNB radio time) against the
# emulator's truth (truth.jsonl, stream time from 0) in range and radial
# velocity: a drone is found in a CPI when a detection is within dr metres
# and dv m/s of it; detections matching no drone are false.
#   score-mono.py <dets.jsonl> <truth.jsonl> <radio start, s> [dr] [dv]
import json, sys
dets = [json.loads(l) for l in open(sys.argv[1])]
truth = [json.loads(l) for l in open(sys.argv[2])]
t0 = float(sys.argv[3])
dr = float(sys.argv[4]) if len(sys.argv) > 4 else 10
dv = float(sys.argv[5]) if len(sys.argv) > 5 else 2.5
nd = len(truth[0]["range"])
found = [0] * nd; seen = [0] * nd; false = 0; ndet = 0
er, ev, ea, ez = [], [], [], []
for c in dets:
    c["dets"] = c["dets"] or []
    t = c["t"] - t0
    if t < truth[0]["t"] or t > truth[-1]["t"] + 0.1:
        continue
    # the truth sample before t, moved on with the radial velocity
    tr = max((x for x in truth if x["t"] <= t), key=lambda x: x["t"])
    rs = [r + v * (t - tr["t"]) for r, v in zip(tr["range"], tr["vr"])]
    used = set()
    for i in range(nd):
        if rs[i] > 1000:
            continue
        seen[i] += 1
        best = None
        for j, d in enumerate(c["dets"]):
            if abs(d["r"] - rs[i]) <= dr and abs(d["vr"] - tr["vr"][i]) <= dv and (best is None or d["snr_db"] > c["dets"][best]["snr_db"]):
                best = j
        if best is not None:
            found[i] += 1; used.add(best)
            er.append(abs(c["dets"][best]["r"] - rs[i])); ev.append(abs(c["dets"][best]["vr"] - tr["vr"][i]))
            if "az" in tr:
                ea.append(abs((c["dets"][best]["az"] - tr["az"][i] + 180) % 360 - 180)); ez.append(abs(c["dets"][best]["zen"] - tr["zen"][i]))
    ndet += len(c["dets"])
    false += len(c["dets"]) - len(used)
def p(a, q):
    a = sorted(a); return a[min(len(a) - 1, int(q * len(a)))] if a else float("nan")
print(f"CPIs scored {sum(1 for c in dets if truth[0]['t'] <= c['t'] - t0 <= truth[-1]['t'] + 0.1)}, detections {ndet}")
for i in range(nd):
    print(f"drone {i}: found in {found[i]} of {seen[i]} CPIs")
tot, tf = sum(seen), sum(found)
print(f"detection rate {tf}/{tot} = {100*tf/max(tot,1):.1f} %; false detections {false}")
print(f"range error p50 {p(er,.5):.2f} m p90 {p(er,.9):.2f} m; radial velocity error p50 {p(ev,.5):.2f} m/s p90 {p(ev,.9):.2f} m/s")
if ea:
    print(f"azimuth error p50 {p(ea,.5):.2f} deg p90 {p(ea,.9):.2f} deg; zenith error p50 {p(ez,.5):.2f} deg p90 {p(ez,.9):.2f} deg")

# SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0
#
# Scores the objects the AF received through the NEF against the emulator's
# drones. Report time = sensing start + gNB radio time; the emulator's time
# = radio time - the radio's start (first receive timestamp).
#   score-af.py <run dir> [lat lon antenna height]
import json, math, re, sys
from datetime import datetime
d = sys.argv[1]
lat0, lon0, h0 = (float(x) for x in sys.argv[2:5]) if len(sys.argv) > 4 else (28.6129409, 77.2290487, 26.68)
log = open(f"{d}/sensing.log").read()
# the gNB's sensing log (TossiCore lines, UTC): when the sensing started, and the radio time of its first record
start = datetime.fromisoformat(re.search(r'^(\d{4}-\d\d-\d\d \d\d:\d\d:\d\d\.\d+) +GNB +SENSING +INFO +Sensing tap open', log, re.M)
                               .group(1).replace(" ", "T") + "+00:00")
t0 = int(re.search(r'First receive record +ts=(\d+)', log).group(1)) / 23.04e6
truth = [json.loads(l) for l in open(f"{d}/truth.jsonl")]
R = 6378137.0
def enu(lat, lon, alt):
    return ((lon - lon0) * math.pi / 180 * R * math.cos(lat0 * math.pi / 180), (lat - lat0) * math.pi / 180 * R, alt - h0)
def drones(t):
    tr = max((x for x in truth if x["t"] <= t), key=lambda x: x["t"])
    out = []
    for r, a, z in zip(tr["range"], tr["az"], tr["zen"]):
        a, z = math.radians(a), math.radians(z)
        out.append((-r * math.sin(z) * math.sin(a), r * math.sin(z) * math.cos(a), r * math.cos(z)))
    return out
def parse_time(v):
    """RFC 3339 with any number of fractional digits (Python 3.10 takes 0, 3 or 6)."""
    v = v.replace("Z", "+00:00")
    if "." in v:
        head, rest = v.split(".", 1)
        i = next((k for k, ch in enumerate(rest) if ch in "+-"), len(rest))
        frac, tz = rest[:i], rest[i:]
        v = head + "." + (frac + "000000")[:6] + tz
    return datetime.fromisoformat(v)
eh, ev, n, far = [], [], 0, 0
for line in open(f"{d}/notifications.jsonl"):
    rep = json.loads(line)["sensingReport"]
    for o in rep.get("sensingResults") or []:
        dt = parse_time(o["detectTime"])
        t = (dt - start).total_seconds() - t0
        if t < truth[0]["t"]:
            continue
        p = enu(o["locInfo"]["point"]["lat"], o["locInfo"]["point"]["lon"], o["locInfo"]["altitude"])
        best = min(drones(t), key=lambda q: math.dist(p, q))
        n += 1
        h, v = math.hypot(p[0] - best[0], p[1] - best[1]), abs(p[2] - best[2])
        if math.dist(p, best) > 20:
            far += 1
        eh.append(h); ev.append(v)
def q(a, f):
    a = sorted(a); return a[min(len(a) - 1, int(f * len(a)))]
print(f"objects scored {n}; within 20 m of a drone {n - far} ({100*(n-far)/max(n,1):.1f} %)")
if not eh:
    print("no objects to score"); sys.exit(0)
print(f"horizontal error p50 {q(eh,.5):.2f} m p90 {q(eh,.9):.2f} m; vertical p50 {q(ev,.5):.2f} m p90 {q(ev,.9):.2f} m")

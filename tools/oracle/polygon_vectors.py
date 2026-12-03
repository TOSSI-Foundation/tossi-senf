# SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0
"""Point in polygon reference for internal/geo from matplotlib Path
(docs/senf-math.md 6.2). Points within 1e-6 m of an edge are left out:
on-edge results are implementation defined in both."""
import os
import sys

import numpy as np
from matplotlib.path import Path

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from common import write  # noqa: E402

rng = np.random.default_rng(20261122)


def dist_to_edges(pol, p):
    best = np.inf
    for i in range(len(pol)):
        a, b = pol[i], pol[(i + 1) % len(pol)]
        ab = b - a
        t = np.clip(np.dot(p - a, ab) / np.dot(ab, ab), 0, 1)
        best = min(best, np.linalg.norm(a + t * ab - p))
    return best


cases = []
for _ in range(500):
    n = int(rng.integers(3, 16))
    # star shaped (possibly concave) polygon, simple by construction
    ang = np.sort(rng.uniform(0, 2 * np.pi, n))
    rad = rng.uniform(100, 2000, n)
    pol = np.c_[rad * np.cos(ang), rad * np.sin(ang)] + rng.uniform(-5000, 5000, 2)
    path = Path(np.vstack([pol, pol[:1]]), closed=True)
    pts = pol.mean(axis=0) + rng.uniform(-2500, 2500, (40, 2))
    keep = [p for p in pts if dist_to_edges(pol, p) > 1e-6]
    inside = path.contains_points(keep).tolist()
    cases.append({'polygon': pol.tolist(), 'points': [p.tolist() for p in keep], 'inside': inside})
write('polygon', cases, __file__)

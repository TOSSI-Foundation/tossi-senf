# SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0
"""Reference DBSCAN labels for internal/cluster from scikit-learn
(algorithm='brute', Euclidean), docs/senf-math.md 4.2."""
import os
import sys

import numpy as np
from sklearn.cluster import DBSCAN

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from common import write  # noqa: E402

rng = np.random.default_rng(20261116)
cases = []
for _ in range(2000):
    dim = int(rng.integers(1, 5))
    k = int(rng.integers(1, 6))
    centres = rng.uniform(-10, 10, size=(k, dim))
    pts = np.vstack([c + rng.normal(scale=rng.uniform(0.1, 1.5), size=(int(rng.integers(1, 15)), dim))
                     for c in centres])
    if rng.random() < 0.5:
        pts = np.vstack([pts, rng.uniform(-12, 12, size=(int(rng.integers(0, 10)), dim))])
    if rng.random() < 0.2:
        pts = np.round(pts)                  # exact distances on the eps boundary
    eps = float(rng.choice([0.5, 1.0, 1.5, 2.0]))
    mp = int(rng.integers(1, 6))
    lab = DBSCAN(eps=eps, min_samples=mp, algorithm='brute').fit(pts).labels_
    cases.append({'points': pts.tolist(), 'eps': eps, 'minPts': mp, 'labels': lab.tolist()})
write('cluster', cases, __file__)

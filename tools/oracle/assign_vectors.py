# SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0
"""Reference assignments for internal/assign from scipy linear_sum_assignment
(docs/senf-math.md 5.4). Forbidden cells are written as null; scipy gets them
as a cost above the sum of all finite costs, which is the documented meaning
of Forbidden (fewest forbidden pairs first, then least cost)."""
import os
import sys

import numpy as np
from scipy.optimize import linear_sum_assignment

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from common import write  # noqa: E402

rng = np.random.default_rng(20261115)
cases = []
for _ in range(4000):
    n, m = int(rng.integers(1, 9)), int(rng.integers(1, 9))
    c = rng.uniform(0, 30, size=(n, m))
    if rng.random() < 0.3:
        c = np.round(c)                      # ties
    forbid = rng.random((n, m)) < rng.uniform(0, 0.7)
    big = 2 * (1 + np.abs(c[~forbid]).sum())
    cc = np.where(forbid, big, c)
    r, k = linear_sum_assignment(cc)
    pairs = [(int(i), int(j)) for i, j in zip(r, k) if not forbid[i, j]]
    cases.append({
        'cost': [[None if forbid[i, j] else float(c[i, j]) for j in range(m)] for i in range(n)],
        'npairs': len(pairs),
        'total': float(sum(c[i, j] for i, j in pairs)),
    })
write('assign', cases, __file__)

# SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0
"""Reference percentiles for internal/metrics from numpy.percentile (linear)."""
import os
import sys

import numpy as np

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from common import write  # noqa: E402

rng = np.random.default_rng(20261121)
cases = []
for _ in range(300):
    x = rng.exponential(5, int(rng.integers(1, 60)))
    if rng.random() < 0.3:
        x = np.round(x)
    p = float(rng.choice([0, 10, 50, 68, 90, 95, 99, 100, rng.uniform(0, 100)]))
    cases.append({'x': x.tolist(), 'p': p, 'v': float(np.percentile(x, p))})
write('metrics', cases, __file__)

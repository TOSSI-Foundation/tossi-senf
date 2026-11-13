# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0
"""Reference values for internal/stat from scipy.stats and scipy.special."""
import os
import sys

import numpy as np
from scipy import special, stats

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from common import write  # noqa: E402

rng = np.random.default_rng(20261119)
gp = []
for _ in range(3000):
    a = float(rng.choice([0.5, 1, 1.5, 2, 2.5, 3, 4.5, 10]) if rng.random() < 0.5 else rng.uniform(0.1, 30))
    x = float(rng.uniform(0, 4 * a + 10))
    gp.append([a, x, float(special.gammainc(a, x))])
q = []
for k in range(1, 13):
    for p in (0.5, 0.68, 0.9, 0.95, 0.99, 0.997, 0.999, 0.9999, 1e-3, 0.3):
        q.append([k, p, float(stats.chi2.ppf(p, k))])
nq = [[p, float(stats.norm.ppf(p))] for p in (1e-6, 0.01, 0.05, 0.16, 0.5, 0.84, 0.9, 0.95, 0.975, 0.99, 0.999999)]
write('stat', {'gammap': gp, 'chi2q': q, 'normq': nq}, __file__)

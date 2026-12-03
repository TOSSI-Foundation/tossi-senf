# SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0
"""Reference values for internal/stat from scipy.stats and scipy.special."""
import os
import sys

import numpy as np
from scipy import optimize, special, stats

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
bi = []
for _ in range(3000):
    a = float(rng.choice([0.5, 1, 2, 16, 64]) if rng.random() < 0.3 else rng.uniform(0.2, 200))
    b = float(rng.choice([1, 8, 64, 1024, 3072]) if rng.random() < 0.3 else rng.uniform(0.2, 5000))
    x = float(rng.uniform(0, 1) if rng.random() < 0.7 else rng.uniform(0, 0.05))
    bi.append([a, b, x, float(special.betainc(a, b, x))])
# CA-CFAR factor on a sum of u exponentials (docs/senf-math.md 7.7), solved
# with scipy's brentq on scipy's betainc
ca = []
for pfa in (1e-2, 1e-3, 1e-4, 1e-6):
    for m in (8, 16, 24, 48, 96):
        for u in (1, 4, 16, 64):
            f = lambda al: 1 - special.betainc(u, m * u, al / (m + al)) - pfa
            ca.append([pfa, m, u, float(optimize.brentq(f, 1e-9, 1e6, xtol=1e-14, rtol=1e-15))])
write('stat', {'gammap': gp, 'chi2q': q, 'normq': nq, 'betai': bi, 'cathr': ca}, __file__)

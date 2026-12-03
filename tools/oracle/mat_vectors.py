# SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0
"""Reference values for internal/mat made with numpy (docs/senf-math.md 9)."""
import os
import sys

import numpy as np

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from common import write  # noqa: E402

rng = np.random.default_rng(20261113)
cases = []
for n in (1, 2, 3, 4, 6, 9):
    for _ in range(20):
        g = rng.normal(size=(n, n)) * rng.uniform(0.01, 100)
        a = g @ g.T + n * 1e-3 * np.eye(n)       # symmetric positive definite
        b = rng.normal(size=(n, 2))
        v = rng.normal(size=n)
        x = rng.normal(size=(n, 3))
        cases.append({
            'a': a.tolist(), 'b': b.tolist(), 'v': v.tolist(), 'x': x.tolist(),
            'chol': np.linalg.cholesky(a).tolist(),
            'inv': np.linalg.inv(a).tolist(),
            'logdet': float(np.linalg.slogdet(a)[1]),
            'solve': np.linalg.solve(a, b).tolist(),
            'maha': float(v @ np.linalg.solve(a, v)),
            'mul_ax': (a @ x).tolist(),
        })
sym2 = []
for _ in range(200):
    g = rng.normal(size=(2, 2))
    a = g @ g.T
    w, vec = np.linalg.eigh(a)                    # ascending
    sym2.append({'a': a.tolist(), 'l1': float(w[1]), 'l2': float(w[0]),
                 'v1': vec[:, 1].tolist()})
notpd = [[[1, 2], [2, 1]], [[0, 0], [0, 1]], [[-1.0]]]
write('mat', {'spd': cases, 'sym2': sym2, 'notpd': notpd}, __file__)

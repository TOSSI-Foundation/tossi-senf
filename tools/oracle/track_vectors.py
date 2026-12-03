# SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0
"""Reference filter runs for internal/track (docs/senf-math.md clause 5).

Motion model from filterpy Q_continuous_white_noise, predict and Joseph form
update from filterpy ExtendedKalmanFilter. The measurement Jacobian is taken
by complex-step differentiation of h(x), so it does not share the analytic
formula used in Go."""
import os
import sys

import numpy as np
from filterpy.common import Q_continuous_white_noise
from filterpy.kalman import ExtendedKalmanFilter
from scipy.linalg import block_diag

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from common import write  # noqa: E402

rng = np.random.default_rng(20261117)


def motion(dt, q, qv):
    f = np.eye(6)
    f[0:3, 3:6] = dt * np.eye(3)
    qq = np.zeros((6, 6))
    for axis, s in enumerate((q, q, qv)):
        b = Q_continuous_white_noise(dim=2, dt=dt, spectral_density=s)
        idx = [axis, axis + 3]
        qq[np.ix_(idx, idx)] = b
    return f, qq


def h_of(obs, x):
    out = []
    for o in obs:
        if o['type'] == 'pos':
            out += list(x[0:3])
        elif o['type'] == 'vel':
            out += list(x[3:6])
        else:
            r = x[0:3] - np.array(o['trp'])
            rho = np.sqrt(np.sum(r * r))      # complex-step safe (no abs)
            out.append(np.dot(r, x[3:6]) / rho)
    return np.array(out)


def jac_cs(obs, x):
    eps = 1e-30
    cols = []
    for k in range(6):
        xc = x.astype(complex)
        xc[k] += 1j * eps
        cols.append(np.imag(h_of(obs, xc)) / eps)
    return np.array(cols).T


def wrap(d, p):
    return ((d + p / 2) % p) - p / 2 if p > 0 else d


def random_obs(x_true):
    kind = rng.choice(['pos', 'vel', 'radial', 'pos+radial', 'pos+vel'])
    obs = []
    if 'pos' in kind:
        g = rng.normal(size=(3, 3))
        c = g @ g.T * rng.uniform(1, 50) + np.eye(3)
        obs.append({'type': 'pos', 'z': list(x_true[0:3] + rng.multivariate_normal(np.zeros(3), c)), 'R': c.tolist()})
    if kind == 'pos+vel' or kind == 'vel':
        c = np.diag(rng.uniform(0.2, 9, 3))
        obs.append({'type': 'vel', 'z': list(x_true[3:6] + rng.normal(size=3) * np.sqrt(np.diag(c))), 'R': c.tolist()})
    if 'radial' in kind:
        for _ in range(int(rng.integers(1, 5))):
            trp = x_true[0:3] + rng.uniform(-800, 800, 3)
            trp[2] = rng.uniform(10, 40)
            r = x_true[0:3] - trp
            vr = r @ x_true[3:6] / np.linalg.norm(r)
            s = rng.uniform(0.1, 2)
            period = float(rng.choice([0.0, 37.47, 18.74]))
            z = vr + rng.normal() * s
            if period > 0:
                z = wrap(z, period)                # the gNB reports it aliased
            obs.append({'type': 'radial', 'trp': trp.tolist(), 'z': [float(z)], 'R': [[s * s]], 'period': period})
    return obs


seqs = []
for _ in range(120):
    xt = np.concatenate([rng.uniform(-1000, 1000, 2), rng.uniform(25, 300, 1), rng.uniform(-40, 40, 2), [0.0]])
    ekf = ExtendedKalmanFilter(dim_x=6, dim_z=1)
    ekf.x = xt + np.concatenate([rng.normal(size=3) * 10, rng.normal(size=3) * 5])
    ekf.P = np.diag([100, 100, 100, 25, 25, 25.0]) * rng.uniform(0.5, 4)
    seq = {'x0': ekf.x.tolist(), 'P0': ekf.P.tolist(), 'steps': []}
    for _ in range(int(rng.integers(3, 15))):
        dt = float(rng.uniform(0.1, 2.5))
        q, qv = float(rng.uniform(0.5, 10)), float(rng.uniform(0.1, 3))
        xt = xt + np.concatenate([xt[3:6] * dt, rng.normal(size=3) * [1, 1, 0.3]])
        f, qq = motion(dt, q, qv)
        ekf.F, ekf.Q = f, qq
        ekf.predict()
        obs = random_obs(xt)
        z = np.concatenate([o['z'] for o in obs])
        rr = block_diag(*[np.array(o['R']) for o in obs])
        periods = []
        for o in obs:
            periods += [o.get('period', 0.0)] * len(o['z'])
        hx = h_of(obs, ekf.x)
        hj = jac_cs(obs, ekf.x)
        y = np.array([wrap(d, p) for d, p in zip(z - hx, periods)])
        s = hj @ ekf.P @ hj.T + rr
        d2 = float(y @ np.linalg.solve(s, y))

        def residual(a, b, periods=periods):
            return np.array([wrap(d, p) for d, p in zip(a - b, periods)])
        ekf.update(z, HJacobian=lambda x, obs=obs: jac_cs(obs, x), Hx=lambda x, obs=obs: h_of(obs, x),
                   R=rr, residual=residual)
        seq['steps'].append({'dt': dt, 'q': q, 'qv': qv, 'obs': obs, 'd2': d2,
                             'x': ekf.x.tolist(), 'P': ekf.P.tolist()})
    seqs.append(seq)

checks = []
for _ in range(50):
    dt = float(rng.uniform(0.05, 5))
    q, qv = float(rng.uniform(0.1, 10)), float(rng.uniform(0.1, 10))
    f, qq = motion(dt, q, qv)
    checks.append({'dt': dt, 'q': q, 'qv': qv, 'Fmat': f.tolist(), 'Qmat': qq.tolist()})
write('track', {'sequences': seqs, 'motion': checks}, __file__)

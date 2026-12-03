# SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0
"""Reference values for internal/fusion (docs/senf-math.md 3.1, 4.5, 4.6).

Point location: the ENU offset R*u at the TRP is taken through PROJ's
inverse topocentric conversion at the TRP and the forward conversion at the
working origin, so the frame rotation M of 3.1 is not used here.
Fusion and velocity: numpy, from the defining equations (information sum,
whitened least squares)."""
import os
import sys

import numpy as np
from pyproj import Transformer

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from common import write  # noqa: E402

rng = np.random.default_rng(20261120)


def topo(lat, lon, h):
    return Transformer.from_pipeline(
        '+proj=pipeline +step +proj=unitconvert +xy_in=deg +xy_out=rad +step +proj=cart +ellps=WGS84 '
        '+step +proj=topocentric +ellps=WGS84 +lat_0=%.15g +lon_0=%.15g +h_0=%.15g' % (lat, lon, h))


def direction(az, zen):
    return np.array([-np.sin(zen) * np.sin(az), np.sin(zen) * np.cos(az), np.cos(zen)])


locate = []
for _ in range(400):
    o = (float(rng.uniform(-60, 60)), float(rng.uniform(-170, 170)), 0.0)
    t = (o[0] + float(rng.uniform(-0.03, 0.03)), o[1] + float(rng.uniform(-0.03, 0.03)), float(rng.uniform(10, 60)))
    az, zen, r = float(rng.uniform(0, 2 * np.pi)), float(rng.uniform(0.05, 1.6)), float(rng.uniform(10, 2000))
    e, n, u = r * direction(az, zen)
    lon, lat, h = topo(*t).transform(e, n, u, direction='INVERSE')
    w = topo(*o).transform(lon, lat, h)
    trp_w = topo(*o).transform(t[1], t[0], t[2])
    locate.append({'origin': o, 'trp': t, 'az': az, 'zen': zen, 'range': r, 'pos': list(w), 'trpPos': list(trp_w)})

fuse = []
for _ in range(300):
    k = int(rng.integers(1, 6))
    covs, pos = [], []
    for _ in range(k):
        g = rng.normal(size=(3, 3))
        covs.append(g @ g.T * rng.uniform(1, 30) + 0.1 * np.eye(3))
        pos.append(rng.uniform(-500, 500, 3))
    info = sum(np.linalg.inv(c) for c in covs)
    c = np.linalg.inv(info)
    p = c @ sum(np.linalg.inv(ci) @ pi for ci, pi in zip(covs, pos))
    fuse.append({'covs': [x.tolist() for x in covs], 'pos': [x.tolist() for x in pos], 'fused': p.tolist(), 'cov': c.tolist()})

vel = []
for _ in range(300):
    n = int(rng.integers(3, 7))
    target = rng.uniform([-400, -400, 30], [400, 400, 300])
    trps = [rng.uniform([-800, -800, 20], [800, 800, 40]) for _ in range(n)]
    v = rng.uniform(-40, 40, 3)
    v[2] = rng.uniform(-3, 3)
    h = np.array([(target - t) / np.linalg.norm(target - t) for t in trps])
    sig = rng.uniform(0.1, 2, n)
    z = h @ v + rng.normal(size=n) * sig
    sw = np.diag(1 / sig)
    vhat, *_ = np.linalg.lstsq(sw @ h, sw @ z, rcond=None)
    cov = np.linalg.inv(h.T @ np.diag(1 / sig ** 2) @ h)
    vel.append({'target': target.tolist(), 'trps': [t.tolist() for t in trps], 'vr': z.tolist(), 'sig': sig.tolist(),
                'v': vhat.tolist(), 'cov': cov.tolist(), 'vdop': float(np.sqrt(np.trace(np.linalg.inv(h.T @ h))))})
write('fusion', {'locate': locate, 'fuse': fuse, 'velocity': vel}, __file__)

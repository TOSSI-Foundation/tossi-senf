# SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0
"""Reference values for internal/geo (docs/senf-math.md clause 1).

Geodetic/ECEF (EPSG:4979 to EPSG:4978) and ENU (+proj=topocentric, EPSG
method 9836) from PROJ through pyproj, the LCS rotation from
scipy's intrinsic Euler rotation 'ZYX' (z, then y', then x'')."""
import os
import sys

import numpy as np
from pyproj import Transformer
from scipy.spatial.transform import Rotation

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from common import write  # noqa: E402

rng = np.random.default_rng(20261114)
to_ecef = Transformer.from_crs('EPSG:4979', 'EPSG:4978', always_xy=True)

geodetic = []
lats = list(rng.uniform(-90, 90, 3000)) + [90, -90, 0, 89.9999999, -89.9999999, 1e-9]
for lat in lats:
    lon = float(rng.uniform(-180, 180))
    h = float(rng.uniform(-1000, 20000))
    x, y, z = to_ecef.transform(lon, lat, h)
    geodetic.append({'lat': lat, 'lon': lon, 'h': h, 'ecef': [x, y, z]})

frames = []
for _ in range(300):
    lat0, lon0 = float(rng.uniform(-85, 85)), float(rng.uniform(-180, 180))
    h0 = float(rng.uniform(-100, 500))
    topo = Transformer.from_pipeline(
        '+proj=pipeline +step +proj=unitconvert +xy_in=deg +xy_out=rad '
        '+step +proj=cart +ellps=WGS84 '
        '+step +proj=topocentric +ellps=WGS84 +lat_0=%.15g +lon_0=%.15g +h_0=%.15g' % (lat0, lon0, h0))
    pts = []
    for _ in range(10):
        # points up to 20 km away, -100 m to 3 km high
        lat = lat0 + float(rng.uniform(-0.18, 0.18))
        lon = lon0 + float(rng.uniform(-0.18, 0.18))
        h = float(rng.uniform(-100, 3000))
        e, n, u = topo.transform(lon, lat, h)
        assert abs(e) < 25e3 and abs(n) < 25e3, (e, n)  # 0.18 degree is under 21 km
        pts.append({'lat': lat, 'lon': lon, 'h': h, 'enu': [e, n, u]})
    frames.append({'origin': [lat0, lon0, h0], 'points': pts})

rot = []
for _ in range(500):
    a, b, c = rng.uniform(-np.pi, np.pi), rng.uniform(-np.pi / 2, np.pi / 2), rng.uniform(-np.pi, np.pi)
    m = Rotation.from_euler('ZYX', [a, b, c]).as_matrix()
    rot.append({'alpha': a, 'beta': b, 'gamma': c, 'r': m.tolist()})

write('geo', {'geodetic': geodetic, 'frames': frames, 'rotations': rot}, __file__)

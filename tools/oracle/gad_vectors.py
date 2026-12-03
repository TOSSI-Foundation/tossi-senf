# SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0
"""Reference TS 23.032 binary encodings for internal/gad (docs/senf-math.md 2).

Each encoding is made here by a separate encoder written from the 23.032
text (bit strings, not byte packing), then decoded by Wireshark's GAD
dissector (tshark, carried in a Diameter SLg Location-Estimate or
Velocity-Estimate AVP). The script stops if Wireshark disagrees with the
values that were meant to be encoded, so testdata only holds encodings that
two independent implementations agree on. Exceptions, each explained where
it is checked: Wireshark 3.6 shows the D bit wrong, shows the ellipse
orientation octet doubled (older coding), and does not decode velocities."""
import math
import os
import struct
import subprocess
import sys
import tempfile

import numpy as np

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from common import write  # noqa: E402

rng = np.random.default_rng(20261118)


def bits(v, n):
    return format(v & ((1 << n) - 1), '0%db' % n)


def lat_n(lat):
    n = min(int(math.floor(abs(lat) * 2 ** 23 / 90)), 2 ** 23 - 1)
    return ('1' if lat < 0 else '0') + bits(n, 23), n


def lon_n(lon):
    n = int(math.floor(lon * 2 ** 24 / 360))
    n = max(-2 ** 23, min(n, 2 ** 23 - 1))
    return bits(n, 24), n


def k_of(r, c, x):
    k = 0
    while k < 127 and c * ((1 + x) ** k - 1) < r:
        k += 1
    return k


def octets(s):
    assert len(s) % 8 == 0
    return bytes(int(s[i:i + 8], 2) for i in range(0, len(s), 8))


cases = []


def add(kind, inp, s, expect):
    cases.append({'kind': kind, 'in': inp, 'hex': octets(s).hex(), 'expect': expect})


for _ in range(400):
    lat, lon = float(rng.uniform(-90, 90)), float(rng.uniform(-180, 180))
    la, nla = lat_n(lat)
    lo, nlo = lon_n(lon)
    add('point', {'lat': lat, 'lon': lon}, '0000' + '0000' + la + lo,
        {'type': 0, 'lat': nla, 'south': lat < 0, 'lon': nlo})
    alt = float(rng.uniform(-500, 12000))
    na = min(int(math.floor(abs(alt))), 2 ** 15 - 1)
    add('pointAlt', {'lat': lat, 'lon': lon, 'alt': alt}, '1000' + '0000' + la + lo + ('1' if alt < 0 else '0') + bits(na, 15),
        {'type': 8, 'lat': nla, 'south': lat < 0, 'lon': nlo, 'alt': na, 'depth': alt < 0})
    smaj, smin = float(rng.uniform(0, 3000)), float(rng.uniform(0, 1000))
    orient, vunc, conf = float(rng.uniform(0, 180)), float(rng.uniform(0, 900)), int(rng.integers(0, 101))
    km, kn, ka = k_of(smaj, 10, 0.1), k_of(smin, 10, 0.1), k_of(vunc, 45, 0.025)
    no = min(int(math.floor(orient)), 179)  # degrees, TS 23.032 v18.3.0 figure 9
    add('pointAltEllipsoid', {'lat': lat, 'lon': lon, 'alt': alt, 'semiMajor': smaj, 'semiMinor': smin,
                              'orientation': orient, 'vertical': vunc, 'confidence': conf},
        '1001' + '0000' + la + lo + ('1' if alt < 0 else '0') + bits(na, 15) + '0' + bits(km, 7) + '0' + bits(kn, 7)
        + bits(no, 8) + '0' + bits(ka, 7) + '0' + bits(conf, 7),
        {'type': 9, 'lat': nla, 'south': lat < 0, 'lon': nlo, 'alt': na, 'depth': alt < 0,
         'kmaj': km, 'kmin': kn, 'orient': no, 'kalt': ka, 'conf': conf})

for _ in range(150):
    n = int(rng.integers(3, 16))
    c = np.array([rng.uniform(-60, 60), rng.uniform(-170, 170)])
    pts = [(float(c[0] + rng.uniform(-0.2, 0.2)), float(c[1] + rng.uniform(-0.2, 0.2))) for _ in range(n)]
    s = '0101' + bits(n, 4)
    exp = []
    for la_, lo_ in pts:
        a, na_ = lat_n(la_)
        b, nb_ = lon_n(lo_)
        s += a + b
        exp.append([na_, la_ < 0, nb_])
    add('polygon', {'points': [[p[0], p[1]] for p in pts]}, s, {'type': 5, 'points': exp})

for _ in range(400):
    ve, vn, vu = (float(x) for x in rng.uniform(-60, 60, 3))
    vu = vu / 4
    hu, vuu = float(rng.uniform(-1, 30)), float(rng.uniform(-1, 30))
    hs = 3.6 * math.hypot(ve, vn)
    b = math.degrees(math.atan2(ve, vn)) % 360
    nb = min(int(math.floor(b)), 359)
    nh = int(math.floor(hs + 0.5))
    nv = min(int(math.floor(abs(3.6 * vu) + 0.5)), 255)

    def unc(u):
        return 255 if u < 0 else min(int(math.ceil(3.6 * u)), 254)
    inp = {'vE': ve, 'vN': vn, 'vU': vu, 'hUnc': hu, 'vUnc': vuu}
    add('velH', inp, '0000' + '000' + bits(nb, 9) + bits(nh, 16), {'type': 0, 'bearing': nb, 'h': nh})
    add('velHV', inp, '0001' + '00' + ('1' if vu < 0 else '0') + bits(nb, 9) + bits(nh, 16) + bits(nv, 8),
        {'type': 1, 'bearing': nb, 'h': nh, 'v': nv, 'down': vu < 0})
    add('velHU', inp, '0010' + '000' + bits(nb, 9) + bits(nh, 16) + bits(unc(hu), 8),
        {'type': 2, 'bearing': nb, 'h': nh, 'hu': unc(hu)})
    add('velHVU', inp, '0011' + '00' + ('1' if vu < 0 else '0') + bits(nb, 9) + bits(nh, 16) + bits(nv, 8)
        + bits(unc(hu), 8) + bits(unc(vuu), 8),
        {'type': 3, 'bearing': nb, 'h': nh, 'v': nv, 'down': vu < 0, 'hu': unc(hu), 'vu': unc(vuu)})

# --- Wireshark check -------------------------------------------------------


def diameter(avp_code, data):
    avp = struct.pack('>I', avp_code) + b'\x80' + (12 + len(data)).to_bytes(3, 'big') + struct.pack('>I', 10415) + data
    avp += b'\0' * ((4 - len(avp) % 4) % 4)
    hdr = b'\x01' + (20 + len(avp)).to_bytes(3, 'big') + b'\x80' + (8388622).to_bytes(3, 'big') \
        + struct.pack('>III', 16777255, 1, 1)
    return hdr + avp


F = ['frame.number', 'gsm_a.gad.location_estimate', 'gsm_a.gad.sign_of_latitude', 'gsm_a.gad.deg_of_latitude',
     'gsm_a.gad.deg_of_longitude', 'gsm_a.gad.D', 'gsm_a.gad.altitude', 'gsm_a.gad.uncertainty_semi_major',
     'gsm_a.gad.uncertainty_semi_minor', 'gsm_a.gad.orientation_of_major_axis', 'gsm_a.gad.uncertainty_altitude',
     'gsm_a.gad.confidence', 'gsm_a.gad.no_of_points', 'gsm_a.gad.velocity_type', 'gsm_a.gad.bearing',
     'gsm_a.gad.horizontal_velocity', 'gsm_a.gad.vertical_speed', 'gsm_a.gad.d', 'gsm_a.gad.uncertainty_speed',
     'gsm_a.gad.h_uncertainty_speed', 'gsm_a.gad.v_uncertainty_speed', '_ws.expert']

with tempfile.TemporaryDirectory() as d:
    with open(os.path.join(d, 'dump.txt'), 'w') as f:
        for c in cases:
            code = 2515 if c['kind'].startswith('vel') else 1242
            msg = diameter(code, bytes.fromhex(c['hex']))
            for off in range(0, len(msg), 16):
                f.write('%06x %s\n' % (off, ' '.join('%02x' % x for x in msg[off:off + 16])))
            f.write('\n')
    subprocess.run(['text2pcap', '-q', '-T', '3868,3868', os.path.join(d, 'dump.txt'), os.path.join(d, 'g.pcap')], check=True)
    out = subprocess.run(['tshark', '-r', os.path.join(d, 'g.pcap'), '-T', 'fields', '-E', 'separator=|',
                          '-E', 'occurrence=a', '-E', 'aggregator=,'] + sum([['-e', x] for x in F], []),
                         check=True, capture_output=True, text=True).stdout.splitlines()

assert len(out) == len(cases), (len(out), len(cases))


def ints(s):
    return [int(x, 0) for x in s.split(',')] if s else []


for c, line in zip(cases, out):
    v = dict(zip(F, line.split('|')))
    e = c['expect']
    bad = []
    if v['_ws.expert']:
        bad.append('expert info ' + v['_ws.expert'])
    if c['kind'].startswith('vel'):
        # Wireshark 3.6 does not decode the Velocity-Estimate AVP. The
        # velocity layouts were checked by eye against TS 23.032 v18.3.0
        # figures 14 to 17 (rendered from the spec) and table 3; figure 17
        # shows type bits 0010, a copy of figure 16, while table 3 gives
        # 0011, which is used. The encoder above is the reference.
        continue
        if ints(v['gsm_a.gad.velocity_type']) != [e['type']]:
            bad.append('type')
        if ints(v['gsm_a.gad.bearing']) != [e['bearing']] or ints(v['gsm_a.gad.horizontal_velocity']) != [e['h']]:
            bad.append('bearing/speed %s %s' % (v['gsm_a.gad.bearing'], v['gsm_a.gad.horizontal_velocity']))
        if 'v' in e and (ints(v['gsm_a.gad.vertical_speed']) != [e['v']] or ints(v['gsm_a.gad.d']) != [int(e['down'])]):
            bad.append('vertical')
        if e['type'] == 2 and ints(v['gsm_a.gad.uncertainty_speed']) != [e['hu']]:
            bad.append('unc')
        if e['type'] == 3:
            # Wireshark 3.6 swaps the display names of the two fields; compare the set in order of the octets
            got = ints(v['gsm_a.gad.v_uncertainty_speed']) + ints(v['gsm_a.gad.h_uncertainty_speed'])
            if sorted(got) != sorted([e['hu'], e['vu']]):
                bad.append('unc both %s' % got)
    else:
        if ints(v['gsm_a.gad.location_estimate']) != [e['type']]:
            bad.append('type %s' % v['gsm_a.gad.location_estimate'])
        pts = e['points'] if e['type'] == 5 else [[e['lat'], e['south'], e['lon']]]
        lat, sgn, lon = ints(v['gsm_a.gad.deg_of_latitude']), ints(v['gsm_a.gad.sign_of_latitude']), ints(v['gsm_a.gad.deg_of_longitude'])
        if lat != [p[0] for p in pts] or sgn != [int(p[1]) for p in pts]:
            bad.append('latitude %s' % lat[:3])
        # Wireshark 3.6 shows the longitude signed for some shapes and
        # unsigned for others; compare the 24 bit field
        if [x & 0xffffff for x in lon] != [p[2] & 0xffffff for p in pts]:
            bad.append('longitude %s vs %s' % (lon[:3], [p[2] for p in pts][:3]))
        # Wireshark 3.6 reads D (direction of altitude) with a 16 bit mask over
        # one octet and always shows 0, so D is checked from the octet itself:
        # bit 8 of octet 8 (TS 23.032 figure 8); the altitude field is right.
        if e['type'] in (8, 9) and (ints(v['gsm_a.gad.altitude']) != [e['alt']]
                                    or (bytes.fromhex(c['hex'])[7] >> 7) != int(e['depth'])):
            bad.append('altitude')
        if e['type'] == 9:
            if ints(v['gsm_a.gad.uncertainty_semi_major']) != [e['kmaj']] or ints(v['gsm_a.gad.uncertainty_semi_minor']) != [e['kmin']]:
                bad.append('ellipse')
            # Wireshark 3.6 shows the octet doubled (older 2 degree coding);
            # the octet itself must hold whole degrees (TS 23.032 v18.3.0)
            if ints(v['gsm_a.gad.orientation_of_major_axis']) != [(2 * e['orient']) & 0xff]:
                bad.append('orientation %s vs %d' % (v['gsm_a.gad.orientation_of_major_axis'], e['orient']))
            if ints(v['gsm_a.gad.uncertainty_altitude']) != [e['kalt']] or ints(v['gsm_a.gad.confidence']) != [e['conf']]:
                bad.append('alt unc / confidence')
        if e['type'] == 5 and ints(v['gsm_a.gad.no_of_points']) != [len(pts)]:
            bad.append('points')
    if bad:
        sys.exit('Wireshark disagrees on %s %s: %s\n%s' % (c['kind'], c['hex'], bad, line))

write('gad', cases, __file__)
nvel = sum(c['kind'].startswith('vel') for c in cases)
print('%d shape encodings confirmed by %s; %d velocity encodings from the figure-checked encoder'
      % (len(cases) - nvel, subprocess.run(['tshark', '--version'], capture_output=True, text=True).stdout.split('\n')[0], nvel))

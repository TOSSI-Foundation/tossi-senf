# SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0
"""Independent implementation of the waveform emulation and processing of
docs/senf-math.md 7.4 to 7.7 (numpy, scipy, py3gpp), on a small asymmetric
configuration, for internal/radar's chain test: received values with and
without noise, range profiles, the detection map, the CFAR cells and the
estimates. Written from the document, not from the Go code."""
import os
import sys

import numpy as np
from py3gpp import nrPRBS, nrSymbolModulate
from scipy import optimize, special

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from common import write  # noqa: E402

C = 299792458.0
cfg = dict(fc=4e9, mu=1, nsc=96, comb=2, L=2, lstart=0, koff=0, nid=17, occ_slots=1, O=16,
           ptx_dbm=60.0, gmax=8.0, nf=5.0, NH=4, NV=2, DH=0.5, DV=0.5, rmax=2000.0,
           pfa=1e-3, gr=1, gd=1, tr=2, td=2, bearing_deg=30.0)
mu = cfg['mu']
scs = 15e3 * 2 ** mu
lam = C / cfg['fc']
tslot = 1e-3 / 2 ** mu
trs = cfg['occ_slots'] * tslot
kprime = {2: [0, 1] * 6}


def sym_start(ns, l):
    # TS 38.211 5.3.1, normal CP, units of 1/30.72 MHz
    t = 0.0
    for i in range(l):
        n = (2048 + 144) * 2 ** -mu
        if ((ns % 2 ** mu) * 14 + i) % (7 * 2 ** mu) == 0:
            n += 16
        t += n
    return t / 30.72e6


def cinit(nid, ns, l):
    return (2**22 * (nid // 1024) + 2**10 * (14 * ns + l + 1) * (2 * (nid % 1024) + 1) + nid % 1024) % 2**31


def prs_symbol(o, i):
    ns = (o * cfg['occ_slots']) % (10 * 2 ** mu)
    l = cfg['lstart'] + i
    first = (cfg['koff'] + kprime[cfg['comb']][i]) % cfg['comb']
    m = (cfg['nsc'] - first + cfg['comb'] - 1) // cfg['comb']
    r = nrSymbolModulate(nrPRBS(cinit(cfg['nid'], ns, l), 2 * m).astype(int), 'QPSK')
    ks = first + cfg['comb'] * np.arange(m)
    t = o * cfg['occ_slots'] * tslot + sym_start(ns, l)
    return ks, np.asarray(r), t


def rot(alpha, beta=0.0, gamma=0.0):
    ca, sa, cb, sb, cg, sg = np.cos(alpha), np.sin(alpha), np.cos(beta), np.sin(beta), np.cos(gamma), np.sin(gamma)
    rz = np.array([[ca, -sa, 0], [sa, ca, 0], [0, 0, 1]])
    ry = np.array([[cb, 0, sb], [0, 1, 0], [-sb, 0, cb]])
    rx = np.array([[1, 0, 0], [0, cg, -sg], [0, sg, cg]])
    return rz @ ry @ rx


R = rot(np.radians(cfg['bearing_deg']))


def lcs_angles(enu):
    g = np.array([enu[1], -enu[0], enu[2]])  # GCS x North, y West, z Up
    l = R.T @ g
    return np.arctan2(l[1], l[0]), np.arctan2(np.hypot(l[0], l[1]), l[2])


def gain(ph, th):
    # TR 38.901 table 7.3-1
    av = -min(12 * ((np.degrees(th) - 90) / 65) ** 2, 30)
    ph = (ph + np.pi) % (2 * np.pi) - np.pi
    ah = -min(12 * (np.degrees(ph) / 65) ** 2, 30)
    return 10 ** ((cfg['gmax'] - min(-(av + ah), 30)) / 10)


targets = [  # ENU position (m) at CPI start, velocity (m/s), RCS m^2, phase
    (np.array([300.0, 450.0, 120.0]), np.array([-15.0, -20.0, 2.0]), 0.08, 0.7),
    (np.array([-150.0, 1100.0, 260.0]), np.array([20.0, -6.0, 0.0]), 0.5, -2.1),
]
nu = cfg['NH'] * cfg['NV']
pre = 10 ** ((cfg['ptx_dbm'] - 30) / 10) / cfg['nsc']
noise = 10 ** ((-174 + 10 * np.log10(scs) + cfg['nf'] - 30) / 10)
rng = np.random.default_rng(20261113)

y0 = np.zeros((cfg['O'], nu, cfg['L'], cfg['nsc'] // cfg['comb']), complex)
y = np.zeros_like(y0)
syms = {}
for o in range(cfg['O']):
    for i in range(cfg['L']):
        ks, a, t = prs_symbol(o, i)
        syms[(o, i)] = (ks, a)
        fk = cfg['fc'] + (ks - cfg['nsc'] // 2) * scs
        acc = np.zeros((nu, len(ks)), complex)
        for pos, vel, rcs, phase in targets:
            p = pos + vel * t
            r = np.linalg.norm(p)
            ph, th = lcs_angles(p)
            amp = np.sqrt(pre * lam ** 2 * rcs / ((4 * np.pi) ** 3 * r ** 4)) * gain(ph, th)
            tau = 2 * r / C
            ry, rz = np.sin(th) * np.sin(ph), np.cos(th)
            nh = np.tile(np.arange(cfg['NH']), cfg['NV'])
            nv = np.repeat(np.arange(cfg['NV']), cfg['NH'])
            steer = np.exp(1j * 2 * np.pi * (nh * cfg['DH'] * ry + nv * cfg['DV'] * rz))
            e = amp * np.exp(1j * phase) * np.exp(-1j * 2 * np.pi * np.mod(fk * tau, 1)) * a
            acc += steer[:, None] * e[None, :]
        y0[o, :, i, :] = acc
        y[o, :, i, :] = acc + np.sqrt(noise / 2) * (rng.standard_normal(acc.shape) + 1j * rng.standard_normal(acc.shape))

# processing, 7.6
nr = 1 << (cfg['nsc'] - 1).bit_length()
# bins up to rmax are tested; the CFAR window needs gr + tr more (7.6 step 3)
nmax = min(int(2 * cfg['rmax'] * nr * scs / C) + 1 + cfg['gr'] + cfg['tr'], nr)
w = 0.5 - 0.5 * np.cos(2 * np.pi * np.arange(cfg['nsc']) / (cfg['nsc'] - 1))
cube = np.zeros((nu, nmax, cfg['O']), complex)
for o in range(cfg['O']):
    for u in range(nu):
        g = np.zeros(nr, complex)
        for i in range(cfg['L']):
            ks, a = syms[(o, i)]
            g[ks] = y[o, u, i, :] * np.conj(a) / np.abs(a) ** 2 * w[ks]
        cube[u, :, o] = (np.fft.ifft(g) * nr)[:nmax]
wd = 0.5 - 0.5 * np.cos(2 * np.pi * np.arange(cfg['O']) / (cfg['O'] - 1))
X = np.fft.fftshift(np.fft.fft((cube - cube.mean(axis=2, keepdims=True)) * wd, axis=2), axes=2)
P = (np.abs(X) ** 2).sum(axis=0)

# 7.7 and the CFAR of step 7
er, ed = cfg['gr'] + cfg['tr'], cfg['gd'] + cfg['td']
M = (2 * er + 1) * (2 * ed + 1) - (2 * cfg['gr'] + 1) * (2 * cfg['gd'] + 1)
notch = 1  # zero Doppler bins |nu| <= 1: not tested, not training (7.6 step 7)


def alpha_for(m):
    return optimize.brentq(lambda al: 1 - special.betainc(nu, m * nu, al / (m + al)) - cfg['pfa'], 1e-9, 1e6, xtol=1e-14)


O = cfg['O']
valid = lambda d: abs(d - O // 2) > notch  # noqa: E731
cells = []
for n in range(er, nmax - er):
    for d in range(O):
        if not valid(d):
            continue
        v = P[n, d]
        nb = [P[n + a, (d + b) % O] for a in (-1, 0, 1) for b in (-1, 0, 1) if (a or b) and 0 <= n + a < nmax]
        if any(x > v for x in nb):
            continue
        tr = [P[n + a, (d + b) % O] for a in range(-er, er + 1) for b in range(-ed, ed + 1)
              if (abs(a) > cfg['gr'] or abs(b) > cfg['gd']) and valid((d + b) % O)]
        m = len(tr)
        if v > alpha_for(m) / m * sum(tr):
            cells.append([n, d, sum(tr) / m])
alpha = alpha_for(M)


def interp(a, b, c):
    la, lb, lc = 10 * np.log10([a, b, c])
    den = la - 2 * lb + lc
    if den >= 0:
        return 0.0
    return float(np.clip((la - lc) / (2 * den), -0.5, 0.5))


dets = []
binr = C / (2 * nr * scs)
period = lam / (2 * trs)
for n, d, noise_m in cells:
    v = P[n, d]
    rho = v / noise_m - 1
    dn = interp(P[n - 1, d], v, P[n + 1, d])
    dd = interp(P[n, (d - 1) % O], v, P[n, (d + 1) % O])
    rng_m = (n + dn) * binr
    vr = -lam * (d - O // 2 + dd) / (2 * O * trs)
    vr = (vr + period / 2) % period - period / 2
    snap = X[:, n, d].reshape(cfg['NV'], cfg['NH'])
    S = np.abs(np.fft.fft2(snap, s=(128, 128))) ** 2
    q, p_ = np.unravel_index(np.argmax(S), S.shape)
    dp = interp(S[q, (p_ - 1) % 128], S[q, p_], S[q, (p_ + 1) % 128])
    dq = interp(S[(q - 1) % 128, p_], S[q, p_], S[(q + 1) % 128, p_])
    psih = ((p_ + dp) / 128 + 0.5) % 1 - 0.5
    psiv = ((q + dq) / 128 + 0.5) % 1 - 0.5
    ry = np.clip(psih / cfg['DH'], -1, 1)
    rz = np.clip(psiv / cfg['DV'], -1, 1)
    th = np.arccos(rz)
    ph = np.arcsin(np.clip(ry / np.sin(th), -1, 1))
    lcs = np.array([np.sin(th) * np.cos(ph), np.sin(th) * np.sin(ph), np.cos(th)])
    g = R @ lcs
    e = np.array([-g[1], g[0], g[2]])
    az = np.arctan2(-e[0], e[1]) % (2 * np.pi)
    zen = np.arctan2(np.hypot(e[0], e[1]), e[2])
    dets.append(dict(n=n, d=d, range=rng_m, vr=float(vr), phi=float(ph), theta=float(th), az=float(az),
                     zen=float(zen), snr=float(rho)))


def cx(a):
    return [np.real(a).ravel().tolist(), np.imag(a).ravel().tolist()]


write('radar_chain', {'cfg': cfg, 'targets': [[p.tolist(), v.tolist(), s, ph] for p, v, s, ph in targets],
                      'shape': list(y.shape), 'y0': cx(y0), 'y': cx(y), 'cube_shape': list(cube.shape),
                      'cube': cx(cube), 'p': P.ravel().tolist(), 'alpha': alpha, 'm': M, 'cells': cells,
                      'dets': dets}, __file__)
print('detections', [(d['n'], d['d'], round(d['range'], 2), round(d['vr'], 3)) for d in dets])

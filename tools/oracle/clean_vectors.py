# SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0
"""Reference values for the successive cancellation of internal/radar
(clean.go), computed with numpy from the definition of the monostatic
range-Doppler map, not from the Go code:

  1. H[l, k] = M[l, k] exp(-j 2 pi k r / Nr) exp(+j 2 pi l d / O) on the used
     REs of the kept symbols (norm[l] > 0), 0 elsewhere;
  2. static removal: per subcarrier k, the mean of H[l, k] over the kept
     symbols that use k is subtracted from them;
  3. range: q[l, n] = norm[l] sum_k w[k] H[l, k] exp(+j 2 pi k n / Nr),
     n < Nmax (w the symmetric Hann window over the subcarriers);
  4. gap filling: a dropped symbol between kept symbols p < l < q with
     q - p <= 5 is (1 - a) q[p] + a q[q], a = (l - p) / (q - p);
  5. Doppler: per range bin, the mean over all O symbols is removed, the
     symmetric Hann window over the symbols applied, the DFT taken
     (exp(-j 2 pi l i / O)) and the axis shifted so that index O/2 is zero
     Doppler.

The vectors: the unit response of four targets on a mask with every
irregularity a loaded TDD gNB gives (allocations changing by slot, comb-4
reference subcarriers, DMRS comb symbols, the uplink part of DDDSU, a
dropped symbol); and maps of four receive elements holding two targets with
known positions and amplitudes plus white noise, for the position
refinement and the cancellation to recover."""
import os
import sys

import numpy as np

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from common import write  # noqa: E402

rng = np.random.default_rng(20261126)

NSC, O, NR, NMAX = 612, 64, 1024, 96


def mask():
    m = np.zeros((O, NSC), dtype=bool)
    k = np.arange(NSC)
    for l in range(O):
        slot, sym = (l // 14) % 5, l % 14
        if slot == 4 or (slot == 3 and sym >= 6):
            continue                                   # uplink
        if sym == 2:
            m[l] = k % 2 == 0                          # DMRS comb
        elif (l // 14) % 3 == 1:
            m[l] = ((k >= 100) & (k < 388)) | (k % 4 == 1)   # narrow allocation, comb-4 elsewhere
        else:
            m[l] = True
    m[40] = False                                      # a dropped symbol
    return m


M = mask()
W = np.hanning(NSC)
WS = W.sum()
S = (M * W).sum(axis=1)
NORM = np.where(S > 0.1 * WS, WS / np.where(S > 0, S, 1), 0.0)
KEPT = NORM > 0


def unit(r, d):
    k = np.arange(NSC)
    l = np.arange(O)
    H = (M & KEPT[:, None]) * np.exp(-2j * np.pi * k * r / NR)[None, :] * np.exp(2j * np.pi * l * d / O)[:, None]
    use = M & KEPT[:, None]
    cnt = use.sum(axis=0)
    mean = np.where(cnt > 0, H.sum(axis=0) / np.where(cnt > 0, cnt, 1), 0)
    H = H - use * mean[None, :]
    # range: the unnormalized inverse DFT over NR points of w H, first NMAX bins
    q = np.fft.ifft(H * W[None, :], n=NR, axis=1)[:, :NMAX] * NR * NORM[:, None]
    for li in range(O):
        if KEPT[li]:
            continue
        p = li - 1
        while p >= 0 and not KEPT[p]:
            p -= 1
        nx = li + 1
        while nx < O and not KEPT[nx]:
            nx += 1
        if p < 0 or nx >= O or nx - p > 5:
            continue
        a = (li - p) / (nx - p)
        q[li] = (1 - a) * q[p] + a * q[nx]
    x = q.T                                            # range bin x symbol
    x = x - x.mean(axis=1, keepdims=True)
    D = np.fft.fft(x * np.hanning(O)[None, :], axis=1)
    return np.roll(D, O // 2, axis=1)                  # index O/2 = zero Doppler


def cplx(a):
    return {'re': [float(v) for v in np.real(a).ravel()], 'im': [float(v) for v in np.imag(a).ravel()]}


units = []
for r, d in ((19.44, -4.12), (7.31, 10.6), (40.0, 1.4), (63.77, -20.25)):
    units.append({'r': r, 'd': d, 'map': cplx(unit(r, d))})

# two targets on four elements, amplitudes per element, and noise
targets = [{'r': 23.37, 'd': 6.42, 'a': [1.0 + 0.2j, 0.7 - 0.6j, -0.4 + 0.9j, 0.1 - 1.0j]},
           {'r': 51.81, 'd': -9.73, 'a': [0.05 - 0.02j, -0.03 + 0.04j, 0.045 + 0.01j, -0.02 - 0.05j]}]
X = np.zeros((4, NMAX, O), dtype=complex)
for t in targets:
    P = unit(t['r'], t['d'])
    for u in range(4):
        X[u] += t['a'][u] * P
peak = np.abs(unit(23.37, 6.42)).max()
noise = 1e-4 * peak
X += noise * (rng.standard_normal(X.shape) + 1j * rng.standard_normal(X.shape)) / np.sqrt(2)

write('clean', {
    'nsc': NSC, 'o': O, 'nr': NR, 'nmax': NMAX,
    'mask': [''.join('1' if v else '0' for v in row) for row in M],
    'norm': [float(v) for v in NORM],
    'units': units,
    'targets': [{'r': t['r'], 'd': t['d'], 'a': cplx(np.array(t['a']))} for t in targets],
    'maps': [cplx(X[u]) for u in range(4)],
    'noise_rms': float(noise),
}, __file__)

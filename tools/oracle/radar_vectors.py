# SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0
"""Reference values for internal/radar (docs/senf-math.md 7.4 to 7.8).

PRS: the Gold sequence and the QPSK mapping from py3gpp (nrPRBS,
nrSymbolModulate), an independent implementation of TS 38.211 5.2.1 and
5.1.3; c_init from the formula of 7.4.1.7.2 written here. FFT: numpy."""
import os
import sys

import numpy as np
from py3gpp import nrPRBS, nrSymbolModulate

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from common import write  # noqa: E402

rng = np.random.default_rng(20261113)


def cinit(nid, ns, l):
    return (2**22 * (nid // 1024) + 2**10 * (14 * ns + l + 1) * (2 * (nid % 1024) + 1) + nid % 1024) % 2**31


prs = []
for nid, ns, l, m in ((0, 0, 0, 16), (1, 0, 0, 16), (511, 7, 3, 1638), (1023, 19, 13, 64), (1024, 3, 2, 64), (4095, 19, 13, 1638)):
    ci = cinit(nid, ns, l)
    bits = nrPRBS(ci, 2 * m).astype(int)
    sym = nrSymbolModulate(bits, 'QPSK')
    prs.append({'nid': nid, 'ns': ns, 'l': l, 'cinit': ci, 'bits': ''.join(str(b) for b in bits[:128]),
                're': [float(x) for x in np.real(sym)], 'im': [float(x) for x in np.imag(sym)]})

fft = []
for n in (1, 2, 8, 64, 4096):
    x = rng.standard_normal(n) + 1j * rng.standard_normal(n)
    f = np.fft.fft(x)
    i = np.fft.ifft(x) * n
    fft.append({'n': n, 'xr': x.real.tolist(), 'xi': x.imag.tolist(), 'fr': f.real.tolist(), 'fi': f.imag.tolist(),
                'ir': i.real.tolist(), 'ii': i.imag.tolist()})
fft3 = []
for n in (3, 6, 24, 1536):
    x = rng.standard_normal(n) + 1j * rng.standard_normal(n)
    f = np.fft.fft(x)
    i = np.fft.ifft(x) * n
    fft3.append({'n': n, 'xr': x.real.tolist(), 'xi': x.imag.tolist(), 'fr': f.real.tolist(), 'fi': f.imag.tolist(),
                 'ir': i.real.tolist(), 'ii': i.imag.tolist()})
write('radar', {'prs': prs, 'fft': fft, 'fft3': fft3}, __file__)

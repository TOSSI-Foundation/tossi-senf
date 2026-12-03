# SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0
"""Shared helpers for the oracle scripts: output location and JSON writing."""
import json
import os
import sys

ROOT = os.path.abspath(os.path.join(os.path.dirname(__file__), '..', '..'))
TESTDATA = os.path.join(ROOT, 'testdata')


def write(name, obj, source):
    """Write obj to testdata/<name>.json with the oracle versions it came from."""
    os.makedirs(TESTDATA, exist_ok=True)
    doc = {'generator': os.path.relpath(source, ROOT),
           'python': sys.version.split()[0], 'oracles': versions(), 'data': obj}
    with open(os.path.join(TESTDATA, name + '.json'), 'w') as f:
        json.dump(doc, f, indent=1, sort_keys=True)
        f.write('\n')
    print('wrote testdata/%s.json' % name)


def versions():
    out = {}
    for m in ('numpy', 'scipy', 'geographiclib', 'sklearn', 'filterpy'):
        try:
            out[m] = __import__(m).__version__
        except ImportError:
            pass
    return out

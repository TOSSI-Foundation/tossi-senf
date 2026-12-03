# SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0
"""Reference NsAP encodings for internal/nsap, made with pycrate compiled from
the provisional module asn1/nsap-draft.asn (an encoder independent of
the SenF's).

  pycrate_asn1compile.py -i asn1/nsap-draft.asn -o <dir>/nsap_oracle
  <venv-asn1>/bin/python tools/oracle/nsap_vectors.py <dir>

Each case holds the message as the Go struct would be written in JSON, and
the APER encoding pycrate makes from the same values. IEs are added in the
order the Go encoder adds them, with the criticalities of the module."""
import base64
import json
import os
import random
import sys

sys.path.insert(0, sys.argv[1])
from nsap_oracle import TOSSI_NsAP_Draft_PDU_Descriptions as D  # noqa: E402

rnd = random.Random(20261123)
OUT = os.path.join(os.path.dirname(os.path.abspath(__file__)), '..', '..', 'testdata', 'nsap.json')

CRIT = ['reject', 'ignore', 'notify']
CAUSE_GROUPS = ['radioNetwork', 'transport', 'protocol', 'misc']
CAUSE_NAMES = [
    ['unspecified', 'requested-area-not-supported', 'sensing-not-supported', 'requested-measurement-type-not-supported',
     'insufficient-resources', 'unknown-measurement-id', 'measurement-stopped-by-gnb'],
    ['transport-resource-unavailable', 'unspecified'],
    ['transfer-syntax-error', 'abstract-syntax-error-reject', 'abstract-syntax-error-ignore-and-notify',
     'message-not-compatible-with-receiver-state', 'semantic-error', 'abstract-syntax-error-falsely-constructed-message', 'unspecified'],
    ['control-processing-overload', 'hardware-failure', 'om-intervention', 'unspecified'],
]
INTERVALS = ['ms120', 'ms240', 'ms480', 'ms1024', 'ms2048']
TRIGGERS = ['object-detected', 'object-lost']
PERF = [('positioningHorizontalAccuracy', ['m0dot5', 'm1', 'm2', 'm10']),
        ('positioningVerticalAccuracy', ['m0dot5', 'm1', 'm5', 'm10']),
        ('velocityHorizontalAccuracy', ['mps0dot1', 'mps1', 'mps1dot5', 'mps15']),
        ('velocityVerticalAccuracy', ['mps1', 'mps1dot5']),
        ('missedDetectionProbability', ['p0dot1', 'p1', 'p2', 'p5']),
        ('falseAlarmProbability', ['p2', 'p3', 'p5'])]
PERF_GO = ['HorizontalAcc', 'VerticalAcc', 'VelocityHAcc', 'VelocityVAcc', 'MissedDetection', 'FalseAlarm']
SCS = ['sCS-15', 'sCS-30', 'sCS-60', 'sCS-120']
SLOTMAX = [9, 19, 39, 79]
TTW = ['v1s', 'v2s', 'v5s', 'v10s', 'v20s', 'v60s']


def b64(b):
    return base64.b64encode(b).decode()


def rbytes(lo, hi):
    return bytes(rnd.randrange(256) for _ in range(rnd.randint(lo, hi)))


def ie(id_, crit, typ, val):
    return {'id': id_, 'criticality': crit, 'value': (typ, val)}


def maybe(p=0.5):
    return rnd.random() < p


def ext_int(lo, hi):
    """A value of INTEGER (lo..hi, ...), sometimes outside the root."""
    r = rnd.random()
    if r < 0.08:
        return hi + rnd.randint(1, 100000)
    if r < 0.12:
        return lo
    if r < 0.16:
        return hi
    return rnd.randint(lo, hi)


# --- IEs: (go value, pycrate value) ---------------------------------------

def gnb_id():
    bits = rnd.randint(22, 32)
    v = rnd.randrange(1 << bits)
    plmn = rbytes(3, 3)
    return {'PLMN': list(plmn), 'ID': v, 'Bits': bits}, {'pLMN-Identity': plmn, 'gNB-ID': ('gNB-ID', (v, bits))}


def text(n):
    alphabet = 'abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 -.()+,/:=?'
    return ''.join(rnd.choice(alphabet) for _ in range(n))


def name(prefix):
    go, py = {}, {}
    forms = [('Visible', prefix + '-NameVisible'), ('UTF8', prefix + '-NameUTF8'), ('Printable', prefix + '-NamePrintable')]
    chosen = [f for f in forms if maybe()] or [rnd.choice(forms)]
    for g, p in chosen:
        n = rnd.choice([1, 2, 3, 20, 150, 151, 200])  # 151 and 200 exercise the extensible size
        # SIZE(1..150, ...): never empty (pycrate would accept an empty
        # UTF8String, whose size constraint is not PER visible)
        s = text(n) if g != 'UTF8' else text(max(1, n // 2)) + 'é' * rnd.randint(0, 3)
        go[g], py[p] = s, s
    return go, py


def area():
    go, py = {}, {}
    if maybe():
        poly = rbytes(1, 40)
        go['Polygon'], py['areaCoordinates'] = b64(poly), ('polygonArea', poly)
    else:
        ref, rad = rbytes(7, 7), rnd.randint(1, 65535)
        go['Circle'] = {'Reference': b64(ref), 'Radius': rad}
        py['areaCoordinates'] = ('circleArea', {'referenceLocation': ref, 'radius': rad})
    if maybe():
        h, lo = ext_int(-450, 10000), ext_int(-450, 10000)
        go['Altitude'] = {'Higher': h, 'Lower': lo}
        py['sensingAreaAltitude'] = {'higherAltitudeThreshold': h, 'lowerAltitudeThreshold': lo}
    return go, py


def area_list():
    items = [area() for _ in range(rnd.randint(1, 16))]
    return [g for g, _ in items], [p for _, p in items]


def trp_list():
    go, py = [], []
    for _ in range(rnd.randint(1, 64 if maybe(0.1) else 4)):
        tid = ext_int(1, 65535)
        if maybe():
            pos = rbytes(9, 9)
            g, p = {'ID': tid, 'Position': b64(pos)}, {'tRP-ID': tid, 'tRPPosition': ('gAD', pos)}
        else:
            ha = [rnd.choice([-2**31, 2**31 - 1, rnd.randint(-2**31, 2**31 - 1)]),
                  rnd.choice([-2**31, 2**31 - 1, rnd.randint(-2**31, 2**31 - 1)]),
                  rnd.choice([-64000, 1280000, rnd.randint(-64000, 1280000)]),
                  rnd.randint(0, 255), rnd.randint(0, 255), rnd.randint(0, 179), rnd.randint(0, 100),
                  rnd.randint(0, 255), rnd.randint(0, 100)]
            names = ['latitude', 'longitude', 'altitude', 'uncertaintySemi-major', 'uncertaintySemi-minor',
                     'orientationOfMajorAxis', 'horizontalConfidence', 'uncertaintyAltitude', 'verticalConfidence']
            gnames = ['Lat', 'Lon', 'Alt', 'SemiMajor', 'SemiMinor', 'Orientation', 'HConf', 'UncAlt', 'VConf']
            g = {'ID': tid, 'HA': dict(zip(gnames, ha))}
            p = {'tRP-ID': tid, 'tRPPosition': ('highAccuracy', dict(zip(names, ha)))}
        if maybe():
            b, d, s = rnd.randint(0, 3599), rnd.randint(0, 3599), rnd.randint(0, 3599)
            g['LCS'], p['lCS-to-GCS'] = {'Bearing': b, 'Downtilt': d, 'Slant': s}, {'bearing': b, 'downtilt': d, 'slant': s}
        if maybe():
            v = rnd.choice([1, 7494, 1000000, rnd.randint(1, 1000000)])
            g['UnambiguousVr'], p['unambiguousRadialVelocity'] = v, v
        go.append(g)
        py.append(p)
    return go, py


def cause():
    g = rnd.randrange(4)
    v = rnd.randrange(len(CAUSE_NAMES[g]))
    return {'Group': g, 'Value': v}, (CAUSE_GROUPS[g], CAUSE_NAMES[g][v])


def diag():
    go, py = {}, {}
    if maybe():
        go['ProcedureCode'] = py['procedureCode'] = rnd.randint(0, 255)
    if maybe():
        t = rnd.randrange(3)
        go['Triggering'], py['triggeringMessage'] = t, ['initiating-message', 'successful-outcome', 'unsuccessful-outcome'][t]
    if maybe():
        c = rnd.randrange(3)
        go['Criticality'], py['procedureCriticality'] = c, CRIT[c]
    if maybe():
        gl, pl = [], []
        for _ in range(rnd.randint(1, 5)):
            c, i, m = rnd.randrange(3), rnd.randint(0, 65535), maybe()
            gl.append({'Criticality': c, 'ID': i, 'Missing': m})
            pl.append({'iECriticality': CRIT[c], 'iE-ID': i, 'typeOfError': 'missing' if m else 'not-understood'})
        go['IEs'], py['iEsCriticalityDiagnostics'] = gl, pl
    return go, py


def mode():
    k = rnd.randrange(3)
    if k == 0:
        return {'Kind': 0}, ('oneTime', {})
    if k == 1:
        i = rnd.randrange(5)
        return {'Kind': 1, 'Interval': i}, ('periodic', {'reportingInterval': INTERVALS[i]})
    ts = [rnd.randrange(2) for _ in range(rnd.randint(1, 8))]
    return {'Kind': 2, 'Triggers': ts}, ('eventTriggered', {'eventTriggerList': [{'eventTriggerCondition': TRIGGERS[t]} for t in ts]})


def perf():
    go, py = {}, {}
    for (pn, names), gn in zip(PERF, PERF_GO):
        if maybe():
            i = rnd.randrange(len(names))
            go[gn], py[pn] = i, names[i]
        else:
            go[gn] = -1
    return go, py


def tnl():
    n = rnd.choice([4, 16])
    a = rbytes(n, n)
    port = rnd.randrange(65536)
    return {'Address': b64(a), 'Port': port}, {'endpointIPAddress': (int.from_bytes(a, 'big'), 8 * n), 'portNumber': port.to_bytes(2, 'big')}


def timestamp():
    s = rnd.randrange(4)
    sfn, slot = rnd.randint(0, 1023), rnd.randint(0, SLOTMAX[s])
    go = {'SFN': sfn, 'SCS': s, 'Slot': slot}
    py = {'systemFrameNumber': sfn, 'slotIndex': (SCS[s], slot)}
    if maybe():
        v = rnd.randrange(1 << 64)
        go['NTP'], py['measurementTime'] = v, (v, 64)
    return go, py


def point():
    g = {'Range': rnd.randint(0, 65535), 'RadialVelocity': rnd.randint(-20000, 20000), 'Azimuth': rnd.randint(0, 3599),
         'Zenith': rnd.randint(0, 1800), 'Power': rnd.randint(-1500, 1500)}
    p = {'range': g['Range'], 'radialVelocity': g['RadialVelocity'], 'azimuth': g['Azimuth'], 'zenith': g['Zenith'], 'power': g['Power']}
    if maybe():
        g['Confidence'] = p['confidence'] = rnd.randint(0, 100)
    if maybe():
        u = [rnd.randint(0, 10000), rnd.randint(0, 10000), rnd.randint(0, 3600), rnd.randint(0, 3600)]
        g['Uncertainty'] = {'Range': u[0], 'RadialVelocity': u[1], 'Azimuth': u[2], 'Zenith': u[3]}
        p['pointUncertainty'] = {'rangeStd': u[0], 'radialVelocityStd': u[1], 'azimuthStd': u[2], 'zenithStd': u[3]}
    return g, p


def results():
    if maybe(0.7):
        gt, pt = [], []
        for _ in range(rnd.randint(1, 4)):
            tid = ext_int(1, 65535)
            tg, tp = timestamp()
            gp, pp = [], []
            for _ in range(rnd.randint(1, 3)):
                port = ext_int(0, 63)
                pts = [point() for _ in range(rnd.choice([0, 1, 2, 5, 40]))]
                gp.append({'Port': port, 'Points': [x for x, _ in pts]})
                pp.append({'antennaPortID': port, 'pointList': [y for _, y in pts]})
            gt.append({'TRPID': tid, 'Time': tg, 'Ports': gp})
            pt.append({'tRP-ID': tid, 'timeStamp': tp, 'antennaPortList': pp})
        return {'Objects': False, 'TRPs': gt}, ('pointResults', {'tRPSensingMeasurementList': pt})
    go, py = [], []
    for _ in range(rnd.randint(1, 5)):
        oid = ext_int(0, 65535)
        g, p = {'ID': oid}, {'objectID': oid}
        if maybe():
            tg, tp = timestamp()
            g['Time'], p['timeAssociation'] = tg, tp
        if maybe(0.7):
            sets = []
            gs = []
            for _ in range(rnd.randint(1, 3)):
                pos, vel = rbytes(1, 20), rbytes(1, 10)
                tg, tp = timestamp()
                gs.append({'Position': b64(pos), 'Velocity': b64(vel), 'Time': tg})
                sets.append({'position3D': pos, 'velocity3D': vel, 'timeStamp': tp})
            g['Detected'], g['Sets'], p['objectPresence'] = True, gs, ('objectDetected', sets)
        else:
            g['Detected'], p['objectPresence'] = False, ('objectNotDetected', 'not-detected')
        go.append(g)
        py.append(p)
    return {'Objects': True, 'List': go}, ('objectResults', {'sensingObjectList': py})


def meas_type():
    t = rnd.randrange(2)
    return t, (['pointInformation', 'objectInformation'][t], {})


# --- messages ---------------------------------------------------------------

def nssetup_req():
    g, ies = {}, []
    g['GNB'], v = gnb_id()
    ies.append(ie(2, 'reject', 'GlobalGNB-ID', v))
    if maybe():
        g['Name'], v = name('gNB')
        ies.append(ie(3, 'ignore', 'GNB-Name', v))
    if maybe():
        g['Areas'], v = area_list()
        ies.append(ie(4, 'reject', 'SupportedAreaList', v))
    if maybe():
        g['TRPs'], v = trp_list()
        ies.append(ie(14, 'ignore', 'TRPInformationList', v))
    return 'NsSetupRequest', g, ('initiatingMessage', 0, 'reject', 'NsSetupRequest', ies)


def nssetup_resp():
    n, v = name('senF')
    return 'NsSetupResponse', {'SenFName': n}, ('successfulOutcome', 0, 'reject', 'NsSetupResponse', [ie(5, 'reject', 'SenF-Name', v)])


def nssetup_fail():
    g, ies = {'TimeToWait': -1}, []
    g['Cause'], v = cause()
    ies.append(ie(0, 'ignore', 'Cause', v))
    if maybe():
        g['Diag'], v = diag()
        ies.append(ie(1, 'ignore', 'CriticalityDiagnostics', v))
    if maybe():
        t = rnd.randrange(6)
        g['TimeToWait'] = t
        ies.append(ie(6, 'ignore', 'TimeToWait', TTW[t]))
    return 'NsSetupFailure', g, ('unsuccessfulOutcome', 0, 'reject', 'NsSetupFailure', ies)


def rancfg():
    g, ies = {}, []
    if maybe():
        g['Name'], v = name('gNB')
        ies.append(ie(3, 'ignore', 'GNB-Name', v))
    if maybe():
        g['Areas'], v = area_list()
        ies.append(ie(4, 'reject', 'SupportedAreaList', v))
    if maybe():
        g['TRPs'], v = trp_list()
        ies.append(ie(14, 'ignore', 'TRPInformationList', v))
    return 'RANConfigurationUpdate', g, ('initiatingMessage', 1, 'reject', 'RANConfigurationUpdate', ies)


def rancfg_ack():
    g, ies = {}, []
    if maybe():
        g['Diag'], v = diag()
        ies.append(ie(1, 'ignore', 'CriticalityDiagnostics', v))
    return 'RANConfigurationUpdateAcknowledge', g, ('successfulOutcome', 1, 'reject', 'RANConfigurationUpdateAcknowledge', ies)


def rancfg_fail():
    g, ies = {}, []
    g['Cause'], v = cause()
    ies.append(ie(0, 'ignore', 'Cause', v))
    if maybe():
        g['Diag'], v = diag()
        ies.append(ie(1, 'ignore', 'CriticalityDiagnostics', v))
    return 'RANConfigurationUpdateFailure', g, ('unsuccessfulOutcome', 1, 'reject', 'RANConfigurationUpdateFailure', ies)


def sens_req():
    mid = ext_int(1, 65535)
    g, ies = {'MeasurementID': mid}, [ie(7, 'reject', 'MeasurementID', mid)]
    g['Mode'], v = mode()
    ies.append(ie(8, 'reject', 'ReportingMode', v))
    g['Area'], v = area()
    ies.append(ie(9, 'reject', 'SensingArea', v))
    g['Type'], v = meas_type()
    ies.append(ie(10, 'reject', 'RequestedMeasurementType', v))
    if maybe():
        g['Perf'], v = perf()
        ies.append(ie(11, 'ignore', 'SensingPerformanceParameters', v))
    if maybe():
        g['TNL'], v = tnl()
        ies.append(ie(12, 'reject', 'TransportLayerInformation', v))
    return 'SensingRequest', g, ('initiatingMessage', 2, 'reject', 'SensingRequest', ies)


def with_mid(kind, proc, pdu, typ, crit='reject'):
    mid = ext_int(1, 65535)
    return mid, {'MeasurementID': mid}, [ie(7, crit, 'MeasurementID', mid)]


def sens_resp():
    _, g, ies = with_mid(0, 0, 0, 0)
    if maybe(0.8):
        g['Results'], v = results()
        ies.append(ie(13, 'reject', 'MeasurementResults', v))
    if maybe():
        g['Diag'], v = diag()
        ies.append(ie(1, 'ignore', 'CriticalityDiagnostics', v))
    return 'SensingResponse', g, ('successfulOutcome', 2, 'reject', 'SensingResponse', ies)


def sens_fail():
    _, g, ies = with_mid(0, 0, 0, 0)
    g['Cause'], v = cause()
    ies.append(ie(0, 'ignore', 'Cause', v))
    if maybe():
        g['Diag'], v = diag()
        ies.append(ie(1, 'ignore', 'CriticalityDiagnostics', v))
    return 'SensingFailure', g, ('unsuccessfulOutcome', 2, 'reject', 'SensingFailure', ies)


def sens_mod():
    _, g, ies = with_mid(0, 0, 0, 0)
    if maybe():
        g['Area'], v = area()
        ies.append(ie(9, 'reject', 'SensingArea', v))
    if maybe():
        g['Perf'], v = perf()
        ies.append(ie(11, 'ignore', 'SensingPerformanceParameters', v))
    return 'SensingModificationRequest', g, ('initiatingMessage', 3, 'reject', 'SensingModificationRequest', ies)


def sens_mod_resp():
    _, g, ies = with_mid(0, 0, 0, 0)
    if maybe():
        g['Diag'], v = diag()
        ies.append(ie(1, 'ignore', 'CriticalityDiagnostics', v))
    return 'SensingModificationResponse', g, ('successfulOutcome', 3, 'reject', 'SensingModificationResponse', ies)


def sens_mod_fail():
    _, g, ies = with_mid(0, 0, 0, 0)
    g['Cause'], v = cause()
    ies.append(ie(0, 'ignore', 'Cause', v))
    if maybe():
        g['Diag'], v = diag()
        ies.append(ie(1, 'ignore', 'CriticalityDiagnostics', v))
    return 'SensingModificationFailure', g, ('unsuccessfulOutcome', 3, 'reject', 'SensingModificationFailure', ies)


def sens_abort():
    _, g, ies = with_mid(0, 0, 0, 0)
    return 'SensingAbort', g, ('initiatingMessage', 5, 'ignore', 'SensingAbort', ies)


def sens_fail_ind():
    _, g, ies = with_mid(0, 0, 0, 0)
    g['Cause'], v = cause()
    ies.append(ie(0, 'ignore', 'Cause', v))
    return 'SensingFailureIndication', g, ('initiatingMessage', 6, 'ignore', 'SensingFailureIndication', ies)


def sens_report():
    _, g, ies = with_mid(0, 0, 0, 0)
    g['Results'], v = results()
    ies.append(ie(13, 'reject', 'MeasurementResults', v))
    return 'SensingReport', g, ('initiatingMessage', 7, 'ignore', 'SensingReport', ies)


def err_ind():
    g, ies = {}, []
    if maybe():
        mid = ext_int(1, 65535)
        g['MeasurementID'] = mid
        ies.append(ie(7, 'ignore', 'MeasurementID', mid))
    has_cause = maybe()
    if has_cause:
        g['Cause'], v = cause()
        ies.append(ie(0, 'ignore', 'Cause', v))
    if not has_cause or maybe():
        g['Diag'], v = diag()
        ies.append(ie(1, 'ignore', 'CriticalityDiagnostics', v))
    return 'ErrorIndication', g, ('initiatingMessage', 4, 'ignore', 'ErrorIndication', ies)


MAKERS = [nssetup_req, nssetup_resp, nssetup_fail, rancfg, rancfg_ack, rancfg_fail, sens_req, sens_resp, sens_fail,
          sens_mod, sens_mod_resp, sens_mod_fail, sens_abort, sens_fail_ind, sens_report, err_ind]

pdu = D.NsAP_PDU
cases = []
for mk in MAKERS:
    for _ in range(60):
        kind, go, (alt, code, crit, typ, ies) = mk()
        pdu.set_val((alt, {'procedureCode': code, 'criticality': crit, 'value': (typ, {'protocolIEs': ies})}))
        raw = pdu.to_aper()
        pdu.from_aper(raw)  # pycrate must read its own encoding back
        cases.append({'kind': kind, 'go': go, 'hex': raw.hex()})

with open(OUT, 'w') as f:
    json.dump({'generator': 'tools/oracle/nsap_vectors.py', 'asn1': 'asn1/nsap-draft.asn (TOSSI-NsAP-Draft)',
               'oracles': {'pycrate': 'venv-asn1'}, 'data': cases}, f, indent=0)
    f.write('\n')
print('wrote testdata/nsap.json: %d PDUs' % len(cases))

<!--
SPDX-FileCopyrightText: 2026 TOSSI Foundation
SPDX-License-Identifier: Apache-2.0
-->

# SenF mathematics

Every formula the SenF and its test tools use, with its source, the
conventions, and how the code is checked. Code may only implement what is
written here; a change of method changes this file first.

Sources are in `specs/` (3GPP) and `references/pdf/` (papers, read as
`references/txt/`). Short names used below:

| Name | Document |
|---|---|
| [NIST-M] | Blandino et al., "Evaluation of gNB Monostatic Sensing for UAV Use Case", arXiv:2604.02205 |
| [NIST-T] | Varshney et al., "Multi-TRP Assisted UAV Detection in 3GPP 5G-Advanced ISAC Network", arXiv:2604.26113 |
| [BRAUN] | Braun, Schu, Sturm, Jondral, "On the Single-Target Accuracy of OFDM Radar Algorithms", PIMRC 2011 |
| [BRAUN-T] | Braun, "OFDM Radar Algorithms in Mobile Communication Networks", KIT dissertation, 2014 |
| [LEV] | Levanon, "Detection Loss Due to Interfering Targets in Ordered Statistics CFAR", IEEE TAES 24(6), 1988 (summarizes Rohling 1983) |
| [DBSCAN] | Ester, Kriegel, Sander, Xu, "A Density-Based Algorithm for Discovering Clusters...", KDD 1996 |
| [EPSG] | IOGP Guidance Note 7-2, Coordinate Conversions and Transformations (2009 edition) |
| [BS] | Bar-Shalom, Li, Kirubarajan, Estimation with Applications to Tracking and Navigation, Wiley 2001 (textbook, not in `references/`; the formulas used are standard and each is checked numerically) |
| [TI] | Texas Instruments, "Tracking radar targets with multiple reflection points" |

Oracles (independent implementations used only in tests, never shipped):
GeographicLib 2.1 (Karney), scipy 1.15 (`linear_sum_assignment`,
`stats.chi2`, `stats.norm`), scikit-learn 1.7 (`DBSCAN`), filterpy 2.0
(`KalmanFilter`), numpy, pycrate (ASN.1). They live in the venv
`~/.local/nwdaf/venvs/senf-oracle`. Test vectors made with them are
committed under `testdata/` with the script that made them, so `go test`
needs no Python.

Notation: vectors bold in text, plain in code; ' is transpose; angles in
radians inside the code, degrees only at the protocol edge.

---

## 1. Coordinates

### 1.1 Ellipsoid

WGS 84: a = 6378137 m, 1/f = 298.257223563 (EPSG ellipsoid 7030),
e² = 2f - f², b = a(1 - f). All positions on the interfaces are WGS 84
(TS 23.032 clause 4, TS 38.455 TRP positions).

### 1.2 Geodetic to geocentric (ECEF)  [EPSG 2.2.1, method 9602]

    ν = a / sqrt(1 - e² sin²φ)
    X = (ν + h) cos φ cos λ
    Y = (ν + h) cos φ sin λ
    Z = ((1 - e²) ν + h) sin φ

φ latitude, λ longitude, h ellipsoidal height.

### 1.3 Geocentric to geodetic  [EPSG 2.2.1 reverse, Bowring 1976]

    p = sqrt(X² + Y²),  ε = e² / (1 - e²)
    q = atan2(Z a, p b)
    φ = atan2(Z + ε b sin³q, p - e² a cos³q)
    λ = atan2(Y, X)

then one refinement: q = atan2((1 - f) sin φ, cos φ) (the parametric
latitude of the current φ) and recompute φ with the same formula. Height
in the form that is stable at all latitudes, including the poles:

    h = p cos φ + Z sin φ - a sqrt(1 - e² sin²φ)

(algebraically equal to p / cos φ - ν). Required error: < 1 mm in position
for -1 km < h < 20 km.

Check: 10⁵ random points against GeographicLib `Geocentric.Forward` and
`Reverse`; round trip geodetic to ECEF to geodetic < 1e-9 degree and 1 mm.

### 1.4 ECEF to local ENU  [EPSG 2.2.3, method 9836]

For an origin (φ0, λ0, h0) with ECEF (X0, Y0, Z0):

    [E]   [ -sin λ0          cos λ0          0      ] [X - X0]
    [N] = [ -sin φ0 cos λ0  -sin φ0 sin λ0   cos φ0 ] [Y - Y0]
    [U]   [  cos φ0 cos λ0   cos φ0 sin λ0   sin φ0 ] [Z - Z0]

and the transpose for the inverse. The SenF does all tracking in one ENU
frame per subscription, with the origin at the centroid of the target
area on the ellipsoid (h0 = 0). Over 10 km the frame's curvature error
(Earth radius 6371 km) is about d²/(2R) = 7.8 m in height at 10 km and
0.2 m at 1.6 km; positions are always converted through ECEF, never by a
flat-earth approximation, so this is not an error of the conversion, only
of the meaning of "up". Event altitudes are compared after converting back
to geodetic height.

Check: GeographicLib `LocalCartesian` on 10⁵ random pairs, < 1 mm.

### 1.5 Angles and the direction vector

Reported angles follow TS 38.455 / TS 38.215 for the GCS: azimuth φ
counter-clockwise from geographic North, zenith θ from the local vertical
(0 = straight up, 90° = horizon). In ENU:

    u(φ, θ) = ( -sin θ sin φ,  sin θ cos φ,  cos θ )

(φ = 0 points North, φ = 90° points West). Inverse for a vector d:

    θ = atan2(sqrt(d_E² + d_N²), d_U),  φ = atan2(-d_E, d_N)  wrapped to [0, 2π)

(not acos(d_U / |d|), which loses about 1e-9 rad near the zenith and nadir;
found by the round trip test).

TS 38.901 7.1 uses azimuth from +x; we never use that form on the wire.

Check: unit tests on the four cardinal directions and zenith; round trip
on random vectors.

### 1.6 LCS to GCS  [TS 38.901 clause 7.1.3]

Rotation by bearing α about z, then downtilt β about the new y, then
slant γ about the new x (intrinsic z, y', x''):

    R = Rz(α) Ry(β) Rx(γ)
    Rz(α) = [[cos α, -sin α, 0], [sin α, cos α, 0], [0, 0, 1]]
    Ry(β) = [[cos β, 0, sin β], [0, 1, 0], [-sin β, 0, cos β]]
    Rx(γ) = [[1, 0, 0], [0, cos γ, -sin γ], [0, sin γ, cos γ]]

38.901 defines this with its own x axis. When a gNB reports angles in LCS,
the LCS to GCS angles come from TS 38.455 9.2.69 (in the NRPPa sense, x
axis = geographic North). The SenF computes the LCS direction with the
38.901 spherical form ρ' = (sin θ' cos φ', sin θ' sin φ', cos θ'), rotates
with R, then maps the result (x = North, y = West, z = Up) to ENU as
(E, N, U) = (-y, x, z).

Check: R is orthonormal with det 1; known cases (α only rotates azimuth by
α; β = 90° maps boresight to straight down); the LMF's bearing conversion
(`internal/uplink.Bearing`) agrees for β = γ = 0; angles from 38.901
eqs. 7.1-7 and 7.1-8 written independently in numpy agree to 1e-12.

## 2. TS 23.032 coding

### 2.1 Point  [23.032 6.1]

Latitude: sign bit, N on 23 bits with N ≤ 2²³ |X| / 90 < N + 1 (N = 2²³-1
also covers 90°). Longitude: N on 24 bits two's complement with
N ≤ 2²⁴ X / 360 < N + 1. Decoding takes the centre of the cell:
X = (N + 0.5) · 90 / 2²³ for latitude (sign applied), and the same with
360 / 2²⁴ for longitude. Resolution 1.07e-5 degree (about 1.2 m north,
less east).

### 2.2 Uncertainty  [23.032 6.2, 6.4]

Horizontal r = C((1 + x)^K - 1), C = 10, x = 0.1, K in 0..127.
Altitude h = C((1 + x)^K - 1), C = 45, x = 0.025.
Encoding picks the smallest K whose r covers the value (never reports a
smaller uncertainty than computed). The LMF's `internal/gad.quantize` does
this for the JSON forms and is reused.

### 2.3 Altitude  [23.032 6.3]

15 bits, N ≤ a < N + 1, direction bit 0 = height, 1 = depth (WGS 84
ellipsoid). The NsAP Sensing Area Altitude uses plain INTEGER metres
(-450..10000, TS 38.483 9.2.1.11).

### 2.4 Polygon  [23.032 7.3.4]

Shape type 0101, 4 bits number of points (3..15), then each point as 2.1.
Used for `areaCoordinates-r19 polygonArea` (TS 38.331) in NsAP and for
GeographicArea polygons on the SBI.

### 2.5 Velocity  [23.032 clause 8]

Horizontal speed in km/h (16 bits, rounding to nearest), bearing in whole
degrees **clockwise from North** (9 bits), vertical speed in km/h (8 bits)
with a direction bit (0 = up), uncertainty speed in km/h (255 = not
given). From an ENU velocity (vE, vN, vU) in m/s:

    hSpeed = 3.6 sqrt(vE² + vN²),  bearing = atan2(vE, vN) in [0, 360)
    vSpeed = 3.6 |vU|,  direction = up if vU ≥ 0

Check: 2.1 to 2.5 against the 23.032 example tables (uncertainty K = 20
gives 57.3 m, altitude K = 20 gives 28.7 m), round trips, and the LMF's
existing tests.

### 2.6 Confidence of a shape from a covariance

For a Gaussian error with horizontal covariance P_h (2x2) and confidence c
(0..1), the ellipse with semi-axes k sqrt(λ1), k sqrt(λ2), where λ are the
eigenvalues of P_h, contains the truth with probability c when

    k² = χ²₂⁻¹(c) = -2 ln(1 - c)

The ellipse orientation in 23.032 is the angle of the major axis
**clockwise from North** in whole degrees (0..179). For the vertical
direction k = Φ⁻¹((1 + c)/2). For the 3D uncertainty ellipsoid with
confidence c, k² = χ²₃⁻¹(c).

Check: scipy `chi2.ppf` and `norm.ppf`; Monte Carlo coverage of 10⁶ draws
within 0.1 % of c.

## 3. Sensing geometry

### 3.1 Mono-static point

A TRP at ECEF position T reports range R, azimuth φ, zenith θ, radial
velocity v_r for a point. Then

    P = T + R · u_ECEF(φ, θ)

where u_ECEF is u (1.5) rotated from the TRP's ENU frame to ECEF (the
transpose matrix of 1.4 at the TRP). In the subscription frame this is
P = T_s + R · (M u) with T_s the TRP position in the subscription frame and
M = R_s R_t' the rotation from the TRP's ENU axes to the subscription ENU
axes (R_t, R_s the matrices of 1.4 at the TRP and at the subscription
origin). M differs from the identity by about d/6371 km rad for a TRP d
away (0.16 mrad at 1 km, 8 cm at 500 m range); it is applied, not
neglected. [NIST-M IV-G uses the same form with
its own angle convention.]

### 3.2 Range and radial velocity of a known target

For a target at P with velocity V (same frame as T):

    d = P - T,   R = |d|,   û = d / R
    v_r = û' V   (positive when the target moves away)

The round-trip delay is τ = 2R / c and the Doppler shift is
f_D = -2 v_r / λ (an approaching target gives a positive f_D). [BRAUN eq.
10: d = n c / (2 N Δf), v = m c / (2 f_c M T_O); NIST-M eq. 12.]

c = 299792458 m/s exactly.

### 3.3 Doppler ambiguity

With a sensing occasion every T_rs the measured radial velocity is only
known modulo V_a = λ / (2 T_rs) (the unambiguous interval is
[-V_a/2, V_a/2), i.e. |v_r| < λ / (4 T_rs)). The SenF never assumes a
reported v_r is unambiguous: in gating and in the filter the innovation of
v_r is wrapped into [-V_a/2, V_a/2) (5.4). V_a comes from the gNB in the
point report assistance information, or from configuration.

Examples (4 GHz, λ = 7.49 cm): T_rs = 1 ms ([NIST-M]) gives |v_r| < 18.7
m/s; 0.5 ms gives 37.5 m/s.

## 4. Fusion of one measurement round

One round is the set of Level C points from all selected TRPs that belong
to the same reporting instant (the gNB time stamp, SFN and slot, mapped to
UTC through the Ns Setup time reference or the receive time).

### 4.1 Point position covariance

From the reported (R, φ, θ) and their standard deviations (σ_R, σ_φ,
σ_θ), the ENU covariance of P is by first order propagation

    J = ∂P/∂(R, φ, θ) = [ u,  R ∂u/∂φ,  R ∂u/∂θ ]
    ∂u/∂φ = (-sin θ cos φ, -sin θ sin φ, 0)
    ∂u/∂θ = (-cos θ sin φ,  cos θ cos φ, -sin θ)
    C_P = J diag(σ_R², σ_φ², σ_θ²) J'

σ values: from the report confidence when the gNB gives one, else from
the CRLB of 7.3 at the reported power. The NsAP quantization (0.1 m, 0.1°,
0.01 m/s steps) is added in quadrature: σ² = σ_rep² + step²/12.

The TRP position adds M diag(v_E, v_N, v_U) M' (M the rotation of 3.1):

- **v** is the quantization of the coded position, step²/12 per axis, converted to metres with the WGS 84 radii of curvature at the TRP plus its height.
- **The TS 23.032 point with altitude** (latitude 90/2²³°, longitude 360/2²⁴°, altitude 1 m) gives σ of 0.46 m E, 0.34 m N and 0.29 m U at 48° N.
- **The TS 38.455 9.2.49 high accuracy position** has steps of 4.7 mm (latitude), 6.2 mm (longitude) and 1/128 m, with N = ⌊2³¹ X/90⌋, ⌊2³¹ X/180⌋ and a = N 2⁻⁷ m (TS 23.032 6.1a and 6.3a). Its stated uncertainty adds r_h / sqrt(-2 ln(1 - c)) horizontally and r_v / Φ⁻¹((1 + c)/2) vertically.
- **The error is a bias, not noise.** A TRP's position error is the same in every round, so the tracker cannot average it out. With the 1 m TS 23.032 steps, the resulting track error of about 0.5 m was seen in the waveform evidence run, with reported ellipses far smaller. A TRP used for sensing should therefore send the high accuracy position, which NsAP carries as the TRPPosition CHOICE, mirroring TRPPositionDirectAccuracy of TS 38.455.

Check: J against central finite differences (relative error < 1e-6); C_P
against Monte Carlo of 10⁶ draws at R = 500 m (agrees to 2 % for σ_φ <
1°, documented limit of the linearization).

### 4.2 Clustering inside one TRP  [DBSCAN, Definitions 1 to 5]

A UAV can give several points in one TRP (several paths). Points of one
TRP are clustered with DBSCAN on the scaled vector

    z = (E/s_p, N/s_p, U/s_p, v_r/s_v)

with Euclidean distance, Eps = 1 and MinPts = 1 by default (so every point
belongs to a cluster; MinPts > 1 drops isolated points as noise, an
option for clutter). s_p = 5 m, s_v = 2 m/s by default (configurable).
A cluster gives one detection: the power weighted mean of positions and
of v_r, with covariance C = Σ w_i C_i (w normalized, conservative).
Border points belong to the first cluster that reaches them, visiting
points in report order, which is what [DBSCAN] and scikit-learn do.

Check: labels against scikit-learn `DBSCAN(eps, min_samples,
algorithm='brute')` on 10⁴ random sets, identical up to a renumbering of
clusters (same visiting order).

### 4.3 Association across TRPs  [NIST-T III-B]

All detections of the round, from all TRPs, are grouped by gating, taken
in descending power order (so the result does not depend on the TRP
order): a detection joins the nearest existing group whose centroid is
within d_g (default 20 m, [NIST-T] uses d_3D = 20 m) and that has no
detection from the same TRP yet; otherwise it starts a group. The centroid
is the mean of the member positions. A TRP therefore contributes at most
one detection to a group, the strongest one that gates.

### 4.4 Voting  [NIST-T III-B-2]

A group is a *candidate object* if it has detections from at least v_th
distinct TRPs. Default v_th = 2 where at least two selected TRPs cover the
point, else 1 (an area seen by one TRP only cannot vote). [NIST-T fig. 3:
v_th = 2 gave MDP 0.6 %, FAP 1 % against 0.4 % and 33.8 % for v_th = 1.]
Groups that fail the vote are not dropped: they can update a confirmed
track that they gate with, but never start a track or update a tentative
one (5.5).

### 4.5 Fused position  [NIST-T III-B-3, generalized]

[NIST-T] uses the SNR weighted mean p = Σ γ_i p_i / Σ γ_i. The SenF uses
the inverse covariance weighted mean, which equals it when C_i ∝ 1/γ_i
and is the minimum variance linear estimate otherwise [BS 3.4]:

    C = (Σ C_i⁻¹)⁻¹,   p = C Σ C_i⁻¹ p_i

### 4.6 Velocity from several radial velocities  [NIST-T III-B-3]

Each TRP i measures v_r,i = û_i' V. With H = [û_1'; û_2'; ...] (n x 3) and
weights W = diag(1/σ_v,i²):

    V = (H' W H)⁻¹ H' W v_r,   C_V = (H' W H)⁻¹

[NIST-T] uses the unweighted pseudo-inverse V = H⁺ v_r; with equal σ_v
both agree. V is only computed when H has rank 3 and the velocity dilution of
precision VDOP = sqrt(trace((H' H)⁻¹)) is at most 10 (the factor by which
a radial velocity error grows into the 3D velocity); otherwise only the
radial velocities go to the tracker (5.3). The ambiguous v_r (3.3) are unwrapped first against the
track prediction when there is one (z_i = û_i' V_ref + wrap(v_r,i - û_i'
V_ref)). Without a prediction, aliasing is caught by two tests, and V is
then not reported (only the radial velocities go to the tracker):

- for n ≥ 4, the weighted residual r' W r (r = v_r - H V) exceeds
  χ²_{n-3}⁻¹(0.999); with n = 3 the fit is exact and this test is not
  possible;
- |V| exceeds the physical limit (default 60 m/s, above the 180 km/h of
  TR 38.765 Annex A).

Check: against numpy `lstsq` and an explicit solve on random geometries.

## 5. Tracking

One tracker per subscription, in the subscription's ENU frame.

### 5.1 State and motion model  [BS 6.2.2, continuous white noise acceleration]

    x = (E, N, U, vE, vN, vU)'
    F(T) = [[I, T I], [0, I]]
    Q(T) = q [[T³/3 I, T²/2 I], [T²/2 I, T I]]

with q the acceleration power spectral density in m²/s³ per axis. Default
q = 4 (σ_a about 2 m/s² over 1 s; small UAVs). Separate q_U for the
vertical axis (default 1). T is the time between rounds, not assumed
constant.

Check: F, Q against filterpy `Q_continuous_white_noise(dim=2, dt, q)`
(per axis), and the prediction against filterpy `KalmanFilter.predict`.

### 5.2 Measurement models

Each confirmed group gives one update with up to three parts:

1. Position z_p = p (4.5), h_p(x) = (E, N, U), linear, covariance C.
2. Velocity z_V = V (4.6) when available, linear, covariance C_V.
3. Otherwise, each radial velocity z_i = v_r,i with
   h_i(x) = û_i(x)' v, û_i(x) = (p - T_i)/|p - T_i|, nonlinear.

Jacobian of h_i with r = p - T_i, ρ = |r|, û = r/ρ:

    ∂h_i/∂p = (v - û (û' v)) / ρ      (1 x 3)
    ∂h_i/∂v = û'                       (1 x 3)

(derivation: h = r'v/ρ, ∂h/∂r = v'/ρ - (r'v) r'/ρ³). [TI 7.2 gives the
same partial derivatives in spherical form.]

Check: Jacobian against central finite differences (relative error < 1e-6)
on random states, and the full update against filterpy `ExtendedKalmanFilter`.

### 5.3 Update

Standard EKF update with the Joseph form for the covariance, which keeps P
symmetric positive definite under rounding [BS 5.2.3]:

    ν = z - h(x̂⁻)          (v_r innovations wrapped by 3.3)
    S = H P⁻ H' + R_m
    K = P⁻ H' S⁻¹
    x̂ = x̂⁻ + K ν
    P = (I - K H) P⁻ (I - K H)' + K R_m K'

S is inverted by Cholesky; a failed Cholesky drops the measurement and is
logged. P is symmetrized ((P + P')/2) after each step.

Ambiguous radial velocities: the wrap in ν is only right when the
prediction is closer to the truth than half the period. A radial velocity
with period V_a is therefore used only when 3 sqrt(H_i P⁻ H_i') < V_a / 2
(H_i the row of 5.2); otherwise the track updates from position (and a
gated fused velocity) only. A new track thus learns its velocity from its
first positions (two point initialization, about sqrt(2) σ_p / T, 1.4 m/s
for 1 m and 1 s) before it uses radial velocities. Found necessary in the
simulation: with v = 0 at the start, aliased radial velocities of 45 m/s
targets gave velocities of over 100 m/s and the tracks never confirmed.

Check: against filterpy on 10³ random sequences, states within 1e-9.

### 5.4 Gating and association  [BS 7.4 (gating), Munkres/Kuhn (assignment)]

For track j and group g, the squared Mahalanobis distance d² = ν' S⁻¹ ν
(position part only, plus velocity when both have it). Gate if
d² < χ²_m⁻¹(P_G), P_G = 0.999, m the measurement dimension
(χ²₃⁻¹(0.999) = 16.27). The cost matrix c_jg = d² + ln det S (gated pairs
only, others infinite) is solved with the Hungarian algorithm (global
nearest neighbour, one group per track and one track per group).

Check: χ² values against scipy `chi2.ppf`; assignment against scipy
`linear_sum_assignment` on 10⁴ random rectangular matrices with
forbidden cells (equal total cost; same assignment where unique).

### 5.5 Track management

- A candidate object (4.4) not assigned to a track starts a *tentative*
  track: position from the group; velocity from 4.6 only if it passed the
  aliasing test (n ≥ 4) or no TRP is ambiguous, else 0 with σ_v = 25 m/s
  per axis (half the 180 km/h maximum of TR 38.765). No radial velocity is
  applied at the start (5.3).
- A tentative track is only updated by groups that passed the vote (4.4);
  a confirmed track takes any gated group. Without this rule, the wide
  gate of a new track (σ_v = 25 m/s) let single TRP false points and
  ghosts confirm it (false alarm 29.8 % instead of 2.0 % in the
  simulation, `docs/senf-log.md`).
- Tentative to *confirmed* after M of the last N rounds updated it
  (default 3 of 4). Only confirmed tracks are reported as objects.
- A track is *deleted* after K missed rounds in a row (default 5 for
  confirmed, 2 for tentative) or when sqrt(trace(P_pos)) > 100 m.
- A candidate group closer than d_init to an existing track does not
  start a new track (d_init = d_g = 20 m: no new track inside the
  association gate of an existing one): it is a second return of a tracked
  object (multipath ghost, split association). Track initiation from
  measurements outside existing tracks is the usual rule [BS 7.5]; the
  simulation showed duplicates made by multipath ghosts of two TRPs
  voting together (`docs/senf-log.md`).
- Two confirmed tracks are merged, keeping the older object ID, when for
  3 rounds in a row their position difference is within the gate
  (Mahalanobis with P1 + P2) or closer than d_merge (default 5 m; tight
  covariances can make the Mahalanobis test fail for duplicates).
- Object ID: a UUID per track, kept for the whole life of the track, which
  is what TS 23.137 table 5.4.3-1 asks for "Object Id".

### 5.6 Static clutter

The gNB is expected to remove zero Doppler ([NIST-M] eq. 9 does this by
slow-time mean subtraction). A second static filter in the SenF (no track
start and no tentative update from groups with all |v_r| < v_min) is
available for gNBs that do not, but is off by default (v_min = 0): with
clutter removal already done by the gNB it only removed slow UAVs (found
in the simulation). A hovering UAV inside the gNB's zero Doppler cell is
not reported by the gNB and cannot be sensed; this is a limit of
mono-static sensing with clutter removal, not of the SenF.

## 6. Exposure

### 6.1 Result from a track

- Position: x̂ (E, N, U) to geodetic (1.3, 1.4), reported as
  `PointAltitudeUncertainty` (TS 29.572) with the horizontal ellipse and
  the vertical uncertainty from P at the configured confidence (2.6).
- Velocity: (vE, vN, vU) to `VelocityEstimate` (2.5) with uncertainty
  speed k sqrt(λ_max(P_v,horizontal)) at the same confidence.
- Reported performance parameters (TS 29.571 `SensingPerfParams`):
  horizontal and vertical accuracy at 90 % from P, the same for velocity.

### 6.2 Events  [TS 23.137 table 5.4.2-1, TS 29.545 6.1.6.2.10]

- Inside a polygon: winding number of the point projected into the
  subscription ENU plane against the polygon vertices converted the same
  way (edges are straight in the ENU plane; for polygons below 20 km the
  difference from geodesic edges is below 1 m, documented).
- Enter / leave: the state of each confirmed object (inside or outside)
  changes only after two consecutive rounds agree (hysteresis against
  noise at the border); the event fires on the change.
- Altitude in or out of range: geodetic height against [min, max] with
  the same two-round rule.
- Count above or below thresholds: number of confirmed objects inside the
  target area, two-round rule.
- Time reached: wall clock.

Check: winding number against matplotlib `Path.contains_points` on random
polygons and points; scripted trajectories for the hysteresis.

## 7. GNB side models (test tools only)

### 7.1 Echo power  (radar equation)

    P_r = P_t G_t G_r λ² σ / ((4π)³ R⁴)

with σ drawn as σ_M σ_S, σ_M = -12.81 dBsm for a small UAV and
10 log10 σ_S ~ N(μ, s²), s = 3.74 dB and μ = -(ln 10 / 20) s² so that
E[σ_S] = 1 [TS 38.901 7.9.2.1, eq. 7.9.2-1 and table 7.9.2.1-1].

Check: Monte Carlo mean of σ_S = 1 within 0.5 %.

### 7.2 CFAR thresholds  [LEV eq. 9, Rohling 1983]

Square-law detector, exponential noise, M reference cells:

- CA-CFAR: P_FA = (1 + α/M)^(-M), so α = M (P_FA^(-1/M) - 1).
- OS-CFAR, rank K: P_FA = Π_{i=0}^{K-1} (M - i) / (M - i + α), solved for α
  by bisection (P_FA decreases monotonically in α).

Check: Monte Carlo with 10⁷ noise-only cells, P_FA within 5 % of target
at P_FA = 1e-4.

### 7.3 Accuracy bounds  [BRAUN eqs. 15 to 19]

Single target, N subcarriers, M symbols, SNR per resource element
(after channel estimate) ρ:

    var(R) ≥ 6 / (ρ N (N² - 1) M) · (c / (4π Δf))²
    var(v_r) ≥ 6 / (ρ M (M² - 1) N) · (c / (4π f_c T_O))²

T_O the symbol (or occasion) spacing. For angle with a uniform linear
array of L elements at spacing d (standard result, same form as eq. 15 in
the spatial frequency ω = 2π d/λ cos ψ):

    var(ω) ≥ 6 / (ρ_total L (L² - 1)),   ρ_total = ρ N M

and var(ψ) = var(ω) / (2π d/λ sin ψ)², per axis of a URA.

These are lower bounds valid above the SNR threshold [BRAUN IV-A]; the
fake gNB uses them as the noise standard deviation times a configurable
factor (default 1.5) and declares a miss below the threshold SNR.

Check: the waveform emulator's range and velocity errors at high SNR
against these bounds (should be within a factor of 2).

### 7.3a Level C point generator (fake gNB and component tests)

A model of what a gNB would report, used to test the SenF; it is not part
of the SenF. Per round and TRP, for each true target inside the TRP's
coverage (azimuth within ±60° of the sector boresight, elevation above
-10°, range below R_max):

- SNR after processing: radar equation (7.1) with a new RCS draw per round
  (independent log-normal σ_S, so the echo fluctuates from round to round),
  noise kTBF, plus a processing gain G_p (default 10 log10 of the resource
  elements in a CPI times the sensing resource ratio; configurable).
- Antenna: TR 38.901 table 7.3-1 element pattern on transmit and receive
  (65° beamwidths, 30 dB floors, boresight horizontal), on top of the
  array gain.
- Detected if SNR ≥ the CFAR threshold (default 13 dB) and the target is
  outside the zero Doppler cell (|wrap(v_r)| ≥ λ/(2 T_CPI)), which the gNB's
  slow time mean removal suppresses ([NIST-M] eq. 9 and its fig. 3).
- Errors, zero mean Gaussian: range σ_R = max(CRLB 7.3, Δr/√12) with
  Δr = c/(2B); radial velocity σ_v = max(CRLB 7.3, Δv/√12) with Δv =
  λ/(2 T_CPI); angles σ_θ = θ_3dB / (1.6 √(2 SNR)) with the floor 0.25°,
  θ_3dB ≈ 102°/L for an L element half wavelength row (standard monopulse
  rule of thumb, Richards, Fundamentals of Radar Signal Processing, eq.
  for angle accuracy; documented as a model choice).
- The reported v_r is wrapped (3.3) with the TRP's period.
- With probability p_mp a second point (multipath) at +3 to +10 m range,
  same angles and v_r, 6 to 12 dB weaker.
- False points: Poisson(λ_FA) per TRP and round, uniform in the coverage,
  random v_r over the period, SNR just above the threshold.

The reported standard deviations are the ones used to draw the errors, so
the SenF's covariances are consistent with the data (the realistic case of
a mismatch is tested separately by scaling the reported values).

### 7.4 Sensing reference signal  [TS 38.211 5.2.1, 7.4.1.7.2, 7.4.1.7.3; TR 38.765 6.2]

The Rel-20 sensing RS is not specified. TR 38.765 6.2 leaves its RE mapping, the CPI and the processing to each company. The waveform emulator (phase 7) uses the downlink PRS sequence and comb mapping, as [NIST-M] does, with the occasion spacing as a parameter.

- **Gold sequence (5.2.1).** N_C = 1600; x1(0) = 1 and x1(n) = 0 for n = 1..30; x2 is initialised from c_init = Σ x2(i) 2^i.

      x1(n+31) = (x1(n+3) + x1(n)) mod 2
      x2(n+31) = (x2(n+3) + x2(n+2) + x2(n+1) + x2(n)) mod 2
      c(n)     = (x1(n+N_C) + x2(n+N_C)) mod 2

- **Sequence (7.4.1.7.2).**

      r(m) = (1 - 2 c(2m)) / √2 + j (1 - 2 c(2m+1)) / √2
      c_init = (2^22 ⌊n_ID/1024⌋ + 2^10 (14 n_s + l + 1)(2 (n_ID mod 1024) + 1) + (n_ID mod 1024)) mod 2^31

  - n_ID = dl-PRS-SequenceID (0..4095);
  - n_s is the slot in the frame;
  - l is the symbol in the slot.
- **Mapping (7.4.1.7.3).**

      a(k, l) = β r(m)
      k = m K + ((k_offset + k'(l - l_start)) mod K)

  - k' comes from table 7.4.1.7.3-1 (K = 2: 0, 1, 0, 1, ...).
  - k = 0 is the lowest subcarrier of the carrier; Point A is taken at the carrier edge.
  - With L = K symbols per occasion, every subcarrier is used once per occasion, so destaggering gives the full band.
- **Default parameters.** μ = 1 (30 kHz), 273 PRB (3276 subcarriers), K = 2, L = 2, l_start = 0. One occasion every T_rs = 0.5 ms (one slot, the phase 1a scenario value), and 128 occasions per CPI.
  - The slot timing of 7.4.1.7.4 (T_per of at least 8 slots at μ = 1, repetition factor up to 32) is not followed: the sensing RS timing is open in Rel-20.
- **Symbol timing.** Symbol l of slot n_s starts at:

      t = n_s T_slot + Σ_{i<l} T_sym,i
      T_sym,i = (2048 + 144) κ 2^-μ T_c,   plus 16 κ T_c for the first symbol of each half subframe
      κ T_c = 1/(480000·4096) · 64 s

  The emulator uses these times for the echo phase. The processing treats the symbols of one occasion as simultaneous, as [NIST-M] does.
- **Power.** Energy per RE is P_RE = β² P_t / N_sc, with β = 1 by default: the full carrier power spread over all subcarriers, no comb boost.

Check:

- c(n) and r(m) against py3gpp `nrPRBS` and `nrSymbolModulate('QPSK')`;
- c_init worked by hand for two cases;
- the mapping covers each subcarrier exactly once per occasion.

### 7.5 Echo model  [TR 38.901 7.9.4.1 eqs. 7.9.4-4 and 7.9.4-14, LOS path; 7.3; 7.9.2.1; BRAUN-T eq. 3.17]

For receive element u, subcarrier k and symbol time t, with targets h:

    y_u(k, t) = a(k, t) Σ_h A_h g_h a_u(φ'_h, θ'_h) exp(-j 2π f_k τ_h(t)) exp(j ϕ_h) + n_u(k, t)

- **Frequency.** f_k = f_c + (k - N_sc/2) Δf is the absolute subcarrier frequency.
- **Delay.** τ_h(t) = 2 R_h(t) / c, with the target position updated at every symbol time. This gives the Doppler (f_D = -2 v_r/λ, 3.2), the range migration over the CPI, and the phase step between the symbols of an occasion, with no separate Doppler term.
- **Amplitude.** For the LOS-LOS path of 7.9.4-14 with free space loss on both links, A_h² is the radar equation of 7.1 per RE:

      A_h² = P_RE · λ² σ_h / ((4π)³ R_h⁴)

  with σ_h = σ_M σ_D σ_S (7.9.2.1): σ_D = 1, and σ_S log-normal with 3.74 dB, drawn once per CPI ("unchanged until updated").
- **Antenna gain.** g_h² = G_e(θ', φ')² is the TR 38.901 table 7.3-1 element pattern (8 dBi maximum) on transmit and receive.
  - Transmit is quasi-omni: one element pattern, no array gain, as in [NIST-M].
  - The receive array gain comes from the processing.
- **Steering.**

      a_u = exp(j 2π r̂' · d_u / λ)
      r̂' = (sin θ' cos φ', sin θ' sin φ', cos θ')     (7.9.4-9)

  The element of row n_v and column n_h sits at d_u = (0, n_h d_H λ, n_v d_V λ): a panel in the LCS y-z plane, boresight along x' (TR 38.901 7.3). The LCS is the TRP orientation of 1.6, with downtilt 0 (TR 38.765 Annex A: mechanical tilt to the horizon).
- **Phase.** ϕ_h is uniform, once per CPI.
- **Noise.** n_u is CN(0, σ²) with σ² = k T_0 Δf F (k T_0 = -174 dBm/Hz; F the noise figure), times (1 + 10^{X/10}) when the residual self-interference of TR 38.765 6.2 is on. X = -∞ by default.
- **Not modelled:**
  - the NLOS-coupled paths of 7.9.4-1: their power fraction is dropped, and a link in NLOS is drawn with one path at the true geometry;
  - the background channel of 7.9.4.2;
  - polarisation.

  Optional static reflectors at zero velocity exercise the clutter removal.

Check:

- one target without noise gives the closed form at every RE;
- the mean of |y|² over noise-only REs is σ² within 1 %;
- the Doppler and steering phases agree with a numpy implementation of the same formula to 1e-9.

### 7.6 Processing  [NIST-M IV-A to IV-F]

Per TRP and CPI (O occasions, U receive elements):

1. **LS estimate** on the active REs: ĝ_u(k, l) = y_u(k, l) a*(k, l) / |a(k, l)|².
2. **Destagger.** G_{u,o}[k] = ĝ_u(k, l(k)), where l(k) is the symbol of occasion o that carries subcarrier k.
3. **Range profile.**

       r_{u,o}[n] = Σ_k w_R[k] G_{u,o}[k] exp(+j 2π k n / N_R)

   - N_R is the next power of two of N_sc.
   - w_R is a Hann window, w[k] = 0.5 - 0.5 cos(2π k / (N_sc - 1)).
   - Bin n is R = n c / (2 N_R Δf).
   - Bins up to R_max are tested. The map keeps g_R + t_R bins more, for the training cells of the last ones.
4. **Static clutter removal.** r̃ = r - mean over o of r, per range bin and element.
5. **Doppler.**

       X_u[n, ν] = Σ_o w_D[o] r̃_{u,o}[n] exp(-j 2π o ν / N_D)

   - N_D = O, with w_D Hann and ν in [-N_D/2, N_D/2).
   - Bin ν is f = ν / (N_D T_rs), so v_r = -λ ν / (2 N_D T_rs) (3.2), wrapped (3.3).
6. **Detection map.** P[n, ν] = Σ_u |X_u[n, ν]|² (non-coherent sum over elements, [NIST-M] eq. 13).
7. **CFAR.** A 2D cell-averaging CFAR runs on P: a guard ring g and training ring t around the cell under test (CUT), M training cells, and the threshold of 7.7. The Doppler axis wraps; the range axis does not. A detection must also be the maximum of its 3 × 3 neighbourhood.
   - **Zero-Doppler notch.** The bins |ν| ≤ 1 hold the notch that step 4 leaves, widened by the window. They are neither tested nor used for training. The training average uses the M' cells that remain, with α of 7.7 for M'.
   - **Why the notch rule exists.** Without it, the noise-only false alarm rate was 2.3 times the design at P_FA = 10⁻⁴, all of the excess at |ν| = 2 to 6: training cells in the notch made the noise estimate too low.
   - **Slow targets.** A target with |v_r| inside the notch, below about λ / (2 T_CPI) = 0.6 m/s at baseline, is removed with the static clutter. A strong one can leave residual peaks at |ν| = 2 or 3 with the wrong velocity, as in [NIST-M].
8. **Refinement.** A Gaussian (quadratic in dB) three point interpolation is applied per axis:

       δ = (L₋ - L₊) / (2 (L₋ - 2 L₀ + L₊)),   L = 10 lg P

9. **Angle.**
   - Take the snapshot X_u[n̂, ν̂] on the U = N_V × N_H grid.
   - Run a 2D FFT zero padded to 128 × 128, with no window, so the full array gain is kept.
   - Find the peak (p, q) and interpolate each axis as in step 8.
   - The spatial frequencies are ψ_H = p/128 and ψ_V = q/128, wrapped into [-1/2, 1/2). Then

         sin θ' sin φ' = ψ_H / d_H
         cos θ' = ψ_V / d_V
         φ' = asin(·)    (front half space, cos φ' > 0)

   - Rotate to GCS with the TRP orientation: (Az, Zen) = Angles(LCSToENU(φ', θ')) (1.5, 1.6).
10. **Time stamp.** The report time is the centre of the CPI: the range, velocity and angles are CPI averages.

Check:

- a numpy implementation of steps 1 to 9 on the same input (small grid) gives the same map to 1e-9 and the same detections;
- the false alarm rate on noise-only CPIs matches 7.7;
- range, velocity and angle RMSE against 7.8 by Monte Carlo.

Results (2026-11-13). The noise-free echo agrees with numpy to 1e-9. The cube, the map, the CFAR cells and the estimates agree to single-precision rounding (`tools/oracle/radar_chain.py`, small 4 × 2 configuration). The Monte Carlo is in 7.8.

### 7.7 Threshold for the non-coherent sum

Under noise only, each cell of P is Gamma(U, s): a sum of U exponentials of mean s. The CUT Z and the sum S of the M training cells are independent, and B = Z / (Z + S) is Beta(U, M U). The CUT is declared when Z > (α/M) S, so:

    P_FA(α) = 1 - I_{α/(M+α)}(U, M U)

with I_x(a, b) the regularised incomplete beta function. For U = 1 this is (1 + α/M)^-M (7.2). α is found by bisection. I_x is computed by the continued fraction of Lentz's method (Numerical Recipes 6.4).

Check:

- I_x against scipy.special.betainc. The agreement is 1e-10 relative: the log-gamma terms of the prefactor reach 3·10⁴ for b = 5000.
- α against scipy root finding.
- Monte Carlo of P_FA with Gamma draws.

The cells of the real map are not independent: the Hann windows and the 1.25 times zero padding in range correlate neighbours. On noise-only baseline CPIs with the local maximum condition off, the measured rate was 1.12·10⁻⁴ at a design of 10⁻⁴ (231 events). The design value is kept and the excess recorded. With the local maximum condition at the default 10⁻⁶, there were 0.05 false detections per TRP and CPI.

### 7.8 Reported uncertainties

The post-processing SNR per element is ρ̂ = P[n̂, ν̂] / (U ŝ) - 1, with ŝ the training average divided by U. With the window loss η of the Hann window (η = 1.5 in variance), the standard deviations are:

    σ_R  = η_R · c/(4π Δf) · sqrt(6 / (U ρ̂ (N² - 1)))
    σ_vr = η_D · λ/(4π T_rs) · sqrt(6 / (U ρ̂ (O² - 1)))
    σ_ψH = 1/(2π) · sqrt(6 / (N_V ρ̂ N_H (N_H² - 1)))
    σ_ψV = 1/(2π) · sqrt(6 / (N_H ρ̂ N_V (N_V² - 1)))

N is the number of subcarriers with data. These are the bounds of 7.3 with ρ N O = ρ̂ ([BRAUN-T] eqs. 3.55 to 3.57, in the spatial frequency for the angles). The angle variances follow from the Jacobian of step 9. A floor of bin / √12 applies to range and velocity, and 0.1° to the angles.

These angle variances assume downtilt and slant 0, where GCS zenith equals LCS zenith and GCS azimuth is LCS azimuth plus the bearing. That holds for the TR 38.765 baseline.

Calibration (`tools/radareval`, 40 CPIs per range, one target, σ = -12.81 dBsm, speed 5 to 40 m/s, 2026-11-13):

| | 200 m | 400 m | 600 m | 800 m |
|---|---|---|---|---|
| Post-processing SNR per element | 39 dB | 29 dB | 21 dB | 17 dB |
| RMSE / pure bound, range | 8.1 | 2.6 | 1.8 | 1.9 |
| RMSE / pure bound, radial velocity | 21 | 5.0 | 2.0 | 1.8 |
| RMSE / pure bound, angles | 0.8 to 1.4 | 1.2 | 1.0 to 1.2 | 0.8 to 1.2 |
| RMSE, range | 8 mm | 10 mm | 21 mm | 26 mm |
| RMSE, radial velocity | 8 mm/s | 7 mm/s | 9 mm/s | 10 mm/s |

- **High-SNR floor.** At high SNR the errors stop falling at about 1 cm and 1 cm/s. That comes from the target's motion during the CPI and the phase step between the two symbols of an occasion, which the destagger ignores.
- **Values set.** η_R = η_V = 2, η_A = 1.2, with floors of 0.01 m, 0.01 m/s and 0.02°.
- **Result.** With these values the RMSE is 0.5 to 1.07 times the reported σ, from 200 to 1000 m (second run, seed 2), and the mean errors are below a third of the RMSE.

These accuracies are for the LOS-only echo of 7.5. [NIST-M] reports metre-level single-TRP errors with the full TR 38.901 channel (multipath, background, NLOS), which this emulation does not generate.

### 7.9 Time domain sensing on a real downlink (phase 7b)

The sensing agent (`tools/sensagent`) stands between an OCUDU gNB with a ZMQ radio and the UE, or acts as both radio peers when the gNB runs a test mode UE. It takes the gNB's own downlink samples as the transmitted signal, so the waveform is real NR: SSB, PDCCH, PDSCH with DMRS, at 23.04 Msps, band n3, 20 MHz, 15 kHz. The steps (`internal/radar/td.go`):

1. **Grid.** N = 1536, cyclic prefix 108 samples, and 120 for the first symbol of each half subframe (TS 38.211 5.3.1).
   - The half subframe boundary is found by cyclic prefix correlation (van de Beek, Sandell, Börjesson, IEEE TSP 45(7) 1997).
   - Check on a capture: the QAM amplitude rings of the PDSCH are sharp at that boundary and smeared 30 samples later.
2. **Echo**, per target, in the time domain:

       e[n] = x(n − τ(t_n) f_s) · exp(−j 2π f_c τ(t_n)),   τ = 2R/c

   - The fractional delay uses a 32 tap Blackman windowed sinc. The interpolation point is p = n − d, so the filter is built for the fractional part of −d.
   - The delay is held per block of 256 samples; the carrier phase is exact per sample.
   - Inter-symbol interference for echoes beyond the prefix (about 700 m) and the Doppler inside a symbol are therefore physical.
   - Check: inside the prefix, the demodulated echo over the transmitted value equals exp(−j2π f_k τ) to 2·10⁻⁴.
3. **Amplitude.** The radar equation of 7.5 per RE, scaled so that a used RE carries P_t/N_SC. The receive steering is that of 7.5 (8 × 8 emulated array; OCUDU itself has one antenna). Thermal noise is drawn per RE in the frequency domain, which for white noise has the same distribution as noise added to the samples.
4. **LS estimate on the used REs.** OCUDU's unused REs are digital zeros, more than 60 dB below the used ones, whose power differs by up to 10 dB by channel.
5. **One subcarrier set for the whole CPI.** The loaded symbols are those (not comb) using more than 30 % of the subcarriers of the fullest symbol of the CPI. K is the set of subcarriers used by at least 98 % of the loaded symbols. Each symbol uses K, or K's even part on DMRS symbols (comb). A symbol covering less than 95 % of its set is dropped, so every kept symbol uses the same subcarriers.
   - The fullest symbol, not the carrier, is the reference. With the test UE the gNB fills the band (1152 of 1272 subcarriers). With a real srsUE on TOSSI Core and a 30 Mbit/s downlink it schedules allocations from subcarrier 0 of 384 to 1152 subcarriers, changing from slot to slot, and no symbol reaches 70 % of the carrier. K is then their common part, 378 subcarriers, and the range resolution coarser in proportion (26 m).
   - Keeping only the part of K a symbol has (the earlier rule, a quarter of K) gave Doppler ghosts on such allocations, 13 to 20 dB down.
   - Why this matters: for a target between range bins, the residual phase is linear in the subcarrier index, so its peak value depends on which subcarriers a symbol uses. The scheduler's slot periodic pattern then modulates the slow time and puts copies of every target at multiples of 1 kHz of Doppler, 81.4 m/s apart at 1842.5 MHz. The capture showed them 13 dB below the target before this rule.
6. **Per symbol normalization.** Each symbol's range profile is scaled by the window weight of the whole carrier over that of its used REs.
7. **Gap filling.** Dropped symbols are filled by linear interpolation in slow time, over gaps of up to 4 symbols. OCUDU leaves symbol 8 of every slot almost empty (12 PRB). The interpolated samples are estimates, not observations; at 50 m/s the Doppler phase moves 0.27 rad per symbol.
8. **Processing.** The slow time is every OFDM symbol, T = 0.5 ms / 7, over a CPI of 512 symbols (36.6 ms). The chain is that of 7.6: notch, CFAR, local maximum, interpolation and angle FFT.
9. **Sidelobe blanking** (Config.SidelobeDB = 15 dB, within two range resolutions, 15.7 m). A detection is dropped when a stronger detection lies within that range, or when any map cell or removed static power at nearby ranges does, whatever its Doppler.
   - A target near zero radial velocity sits in the notch and is not detected, but its residual sidelobes are. On orbiting drones, which at times fly tangentially, these gave 10 to 130 false detections per CPI before this rule.
   - Cost: weak targets within 16 m in range of a strong static reflector are blanked as well.
10. **Blanking in the target's beam and Doppler bin** (Config.SidelobeBeamDB = 10 dB, SidelobeBeamDeg = 3°). A detection is dropped when one at least 10 dB stronger lies in the same Doppler bin (within one) and within 3° in direction, at any range.
   - On the partly loaded cell the remaining range leakage of a target lies at its own Doppler and bearing, 14 to 16 dB down, 180 to 450 m away in range: 3 to 5 false detections per CPI before this rule, none after.
   - Cost: a weaker object at the same velocity and bearing as a strong one is not detected.

Checks (2026-11-13):

- **Unit tests:** FFT3 against numpy; the grid offset and demodulation on synthetic OFDM; the echo closed form; one moving target on synthetic OFDM.
- **Replay of a 200 ms OCUDU capture** (`sensagent -replay`):
  - one drone at 420 m: errors of 0.03 to 0.06 m in range, 0.02 m/s in velocity and under 0.08° in angle, against reported σ of 0.06 m, 0.016 m/s and 0.07°;
  - no false detection in 4 of 5 CPIs;
  - three orbiting drones: only the moving ones are detected, no false detections.
- **Limits:**
  - range resolution c/(2 · 19.08 MHz) = 7.9 m;
  - velocity resolution 2.2 m/s;
  - targets with |v_r| under about 3 m/s are removed with the static clutter.
- **Replay of a 200 ms capture with a real srsUE on TOSSI Core** (2026-11-14, ping and 30 Mbit/s UDP to the UE, three orbiting drones, three CPIs): every detection is a drone, within 0.4 m in range, 0.04 m/s and 0.1°; the misses are drones at 1.0 and 3.4 m/s radial velocity.

## 8. Evaluation metrics  [TR 38.765 clause 4.1]

Per drop (or per round in tracking tests), detections and true targets
are associated one to one by the Hungarian algorithm on 3D distance with a
gate (default 20 m, [NIST-T]):

- Missed detection: Σ_n D_n/M_n / N over drops with targets (D_n missed,
  M_n true targets).
- False alarm type 1: fraction of target-free drops with at least one
  object.
- False alarm type 2: Σ_n F_n/K_n over drops with at least one object (F_n
  unassociated objects, K_n objects) divided by that number of drops.
- Horizontal, vertical, velocity errors over associated pairs; reported
  at the 90th percentile.

Objectives (TR 38.765 table 4.2-1): 5 %, 5 %, 5 %, 10 m, 10 m, 5 m/s.

## 9. Numerical rules for the code

- float64 everywhere; no float32.
- Matrices are small fixed sizes (3x3, 6x6); a minimal internal package
  (`internal/mat`) with the needed operations and Cholesky, tested against
  numpy. No external linear algebra dependency.
- Angles normalized at the edges only: azimuth [0, 2π), zenith [0, π].
- Every function that takes a covariance checks it is symmetric and
  positive definite (Cholesky) in debug builds and tests.
- Every random test uses a fixed seed printed on failure.

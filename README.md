<!--
SPDX-FileCopyrightText: 2026 TOSSI Foundation
SPDX-License-Identifier: Apache-2.0
-->

# TOSSI SenF

Sensing Function for TOSSI Core (TS 23.137, TS 29.545, TS 38.48x): detection
and tracking of aerial objects with gNB mono-static sensing. Work in progress.

The mathematics the code implements is specified in `docs/senf-math.md` of
the project workspace; each package is tested against independent
implementations through the vectors in `testdata/`, made by `tools/oracle`
(`make testdata`).

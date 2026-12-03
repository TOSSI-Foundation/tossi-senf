// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package service_test

import "math/rand/v2"

func newRand() *rand.Rand { return rand.New(rand.NewPCG(3, 4)) }

// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package aper

import (
	"fmt"
	"unicode/utf8"
)

// BitString writes a BIT STRING (SIZE (lb..ub[, ...])) of n bits given
// as octets, most significant bit first (16.11): the extension bit when the
// size is extensible, a length determinant, then the bits in an octet
// aligned field.
func (w *Writer) BitString(b []byte, n, lb, ub int, extensible bool) {
	if n > len(b)*8 {
		w.fail(fmt.Errorf("%w: %d bits from %d octets", ErrRange, n, len(b)))
		return
	}
	in := n >= lb && n <= ub
	if extensible {
		w.Bit(!in)
		if !in {
			w.Length(n, 0, -1)
			w.writeBits(b, n)
			return
		}
	} else if !in {
		w.fail(fmt.Errorf("%w: bit string of %d bits not in %d..%d", ErrRange, n, lb, ub))
		return
	}
	if lb == ub {
		if n > 16 {
			w.Align()
		}
		w.writeBits(b, n)
		return
	}
	w.Length(n, lb, ub)
	w.writeBits(b, n)
}

func (w *Writer) writeBits(b []byte, n int) {
	if n > 0 {
		w.Align()
	}
	for i := 0; i < n; i++ {
		w.Bit(b[i/8]&(0x80>>(i%8)) != 0)
	}
}

// BitString reads a BIT STRING (SIZE (lb..ub[, ...])) and returns its bits
// as octets (left aligned) and the number of bits.
func (r *Reader) BitString(lb, ub int, extensible bool) ([]byte, int) {
	var n int
	switch {
	case extensible && r.Bit():
		n = r.Length(0, -1)
	case lb == ub:
		n = lb
		if n > 16 {
			r.Align()
		}
		return r.readBits(n, false), n
	default:
		n = r.Length(lb, ub)
	}
	return r.readBits(n, true), n
}

func (r *Reader) readBits(n int, align bool) []byte {
	if align && n > 0 {
		r.Align()
	}
	if uint(n) > r.Remaining() {
		r.fail(ErrShort)
		return nil
	}
	b := make([]byte, (n+7)/8)
	for i := 0; i < n; i++ {
		if r.Bit() {
			b[i/8] |= 0x80 >> (i % 8)
		}
	}
	return b
}

// Alphabets of the known-multiplier character strings (X.680 41).
type Alphabet int

// Alphabets.
const (
	Printable Alphabet = iota // A-Z a-z 0-9 space ' ( ) + , - . / : = ?
	Visible                   // 0x20 to 0x7e
)

func (a Alphabet) has(c byte) bool {
	if a == Visible {
		return c >= 0x20 && c <= 0x7e
	}
	switch {
	case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		return true
	}
	switch c {
	case ' ', '\'', '(', ')', '+', ',', '-', '.', '/', ':', '=', '?':
		return true
	}
	return false
}

// KnownMultiplierString writes a PrintableString or VisibleString
// (SIZE (lb..ub[, ...])) without a permitted alphabet constraint (30.5):
// in the ALIGNED variant every character takes 8 bits and the characters
// are octet aligned when the string can exceed two octets.
func (w *Writer) KnownMultiplierString(s string, a Alphabet, lb, ub int, extensible bool) {
	n := len(s)
	for i := 0; i < n; i++ {
		if !a.has(s[i]) {
			w.fail(fmt.Errorf("%w: character %q", ErrRange, s[i]))
			return
		}
	}
	in := n >= lb && n <= ub
	if extensible {
		w.Bit(!in)
		if !in {
			w.Length(n, 0, -1)
			w.octets([]byte(s))
			return
		}
	} else if !in {
		w.fail(fmt.Errorf("%w: string of %d characters not in %d..%d", ErrRange, n, lb, ub))
		return
	}
	if lb != ub {
		w.Length(n, lb, ub)
	}
	if ub*8 > 16 && n > 0 {
		w.Align()
	}
	for i := 0; i < n; i++ {
		w.Bits(uint64(s[i]), 8)
	}
}

// KnownMultiplierString reads a PrintableString or VisibleString; a
// character outside the alphabet is an error.
func (r *Reader) KnownMultiplierString(a Alphabet, lb, ub int, extensible bool) string {
	var n int
	switch {
	case extensible && r.Bit():
		b := r.octets(r.Length(0, -1))
		for _, c := range b {
			if !a.has(c) {
				r.fail(fmt.Errorf("%w: character %q", ErrRange, c))
				return ""
			}
		}
		return string(b)
	case lb == ub:
		n = lb
	default:
		n = r.Length(lb, ub)
	}
	if ub*8 > 16 && n > 0 {
		r.Align()
	}
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(r.Bits(8))
		if r.err == nil && !a.has(b[i]) {
			r.fail(fmt.Errorf("%w: character %q", ErrRange, b[i]))
			return ""
		}
	}
	return string(b)
}

// UTF8String writes a UTF8String: its size constraint is not PER visible,
// so it is an unconstrained length and the octets (30.6).
func (w *Writer) UTF8String(s string) {
	if !utf8.ValidString(s) {
		w.fail(fmt.Errorf("%w: invalid UTF-8", ErrRange))
		return
	}
	w.Length(len(s), 0, -1)
	if len(s) > 0 {
		w.octets([]byte(s))
	}
}

// UTF8String reads a UTF8String.
func (r *Reader) UTF8String() string {
	b := r.octets(r.Length(0, -1))
	if r.err == nil && !utf8.Valid(b) {
		r.fail(fmt.Errorf("%w: invalid UTF-8", ErrRange))
		return ""
	}
	return string(b)
}

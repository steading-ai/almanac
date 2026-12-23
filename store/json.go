package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"unicode/utf8"
)

// replacement is U+FFFD, which stands in for what jsonb cannot hold.
const replacement = "\uFFFD"

// The most digits PostgreSQL's numeric holds before and after the decimal point. See
// https://www.postgresql.org/docs/current/datatype-numeric.html.
const (
	mostWhole    = 131072
	mostFraction = 16383
)

// Storable is value as a store keeps it: a copy, with every U+0000, unpaired surrogate and byte
// that is not UTF-8 in its strings and keys replaced by U+FFFD. PostgreSQL's jsonb refuses all
// three, and payloads and recordings hold hostile text, so one crafted title would otherwise
// fail its delivery, or a run's recording, forever. Both stores keep the same value, so neither
// can be told apart by it.
//
// Anything that is not JSON is refused, and so is a number outside jsonb's range, which has no
// stand-in.
func Storable(value json.RawMessage) (json.RawMessage, error) {
	if !json.Valid(value) {
		return nil, errors.New("refused a value that is not JSON")
	}
	out := make([]byte, 0, len(value))
	inString := false
	for i := 0; i < len(value); {
		c := value[i]
		switch {
		case c == '"':
			inString = !inString
			out = append(out, c)
			i++
		case inString && c == '\\':
			kept, n := storableEscape(value[i:])
			out = append(out, kept...)
			i += n
		case inString && c >= utf8.RuneSelf:
			r, n := utf8.DecodeRune(value[i:])
			out = utf8.AppendRune(out, r)
			i += n
		case !inString && (c == '-' || isDigit(c)):
			n := numberLength(value[i:])
			if number := value[i : i+n]; !storableNumber(number) {
				return nil, fmt.Errorf("refused a number outside the range PostgreSQL holds: %.40s", number)
			}
			out = append(out, value[i:i+n]...)
			i += n
		default:
			out = append(out, c)
			i++
		}
	}
	return out, nil
}

// storableEscape is what to keep of the escape that valid JSON text starts with, and how long
// the escape is. A surrogate pair counts as one escape.
func storableEscape(text []byte) (kept []byte, length int) {
	const one, pair = len(`\u0000`), len(`\ud800\udc00`)
	if text[1] != 'u' {
		return text[:2], 2
	}
	switch unit := codeUnit(text); {
	case unit == 0, isLow(unit):
		return []byte(replacement), one
	case isHigh(unit):
		if bytes.HasPrefix(text[one:], []byte(`\u`)) && isLow(codeUnit(text[one:])) {
			return text[:pair], pair
		}
		return []byte(replacement), one
	default:
		return text[:one], one
	}
}

// codeUnit is the UTF-16 code unit of the \u escape text starts with.
func codeUnit(text []byte) uint64 {
	// Four hexadecimal digits always parse, and valid JSON has them.
	unit, _ := strconv.ParseUint(string(text[2:6]), 16, 16)
	return unit
}

func isHigh(unit uint64) bool { return unit >= 0xD800 && unit < 0xDC00 }
func isLow(unit uint64) bool  { return unit >= 0xDC00 && unit < 0xE000 }

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func numberLength(text []byte) int {
	n := 0
	for n < len(text) && (isDigit(text[n]) || bytes.IndexByte([]byte("+-.eE"), text[n]) >= 0) {
		n++
	}
	return n
}

// storableNumber reports whether PostgreSQL's numeric can hold a JSON number.
func storableNumber(number []byte) bool {
	mantissa, exponent := bytes.TrimPrefix(number, []byte("-")), 0
	if at := bytes.IndexAny(mantissa, "eE"); at >= 0 {
		var err error
		if exponent, err = strconv.Atoi(string(mantissa[at+1:])); err != nil || exponent > mostWhole*2 || exponent < -mostWhole*2 {
			return false
		}
		mantissa = mantissa[:at]
	}
	whole, fraction, _ := bytes.Cut(mantissa, []byte("."))
	if len(fraction)-exponent > mostFraction {
		return false
	}
	digits := append(bytes.Clone(whole), fraction...)
	leading := len(digits) - len(bytes.TrimLeft(digits, "0"))
	return leading == len(digits) || len(whole)-leading+exponent <= mostWhole
}

// Package sqlfunc is the SQL functions a Localitas database knows beyond
// stock SQLite: gen_ulid() and fs_fold(), and random() and randomblob()
// drawing from a Source. Core registers them on every connection that
// applies replicated writes or runs a person's SQL, with a Source its
// replicated applies seed, so every node computes the same values; the
// localitas command registers them with Stock to check migrations against
// the functions core runs them with. They are defined here and nowhere else.
package sqlfunc

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"strings"

	sqlite3 "github.com/mattn/go-sqlite3"
	"github.com/oklog/ulid/v2"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// Source is what the functions that are not pure draw from.
type Source interface {
	// Read fills randomblob()'s bytes.
	io.Reader
	// Uint64 is random()'s 64 bits.
	Uint64() uint64
	// ULID is gen_ulid()'s value.
	ULID() (string, error)
}

// Stock draws from crypto/rand and the clock, as stock SQLite's random()
// and randomblob() do.
var Stock Source = stock{}

type stock struct{}

func (stock) Read(p []byte) (int, error) { return rand.Read(p) }

func (stock) Uint64() uint64 {
	var b [8]byte
	rand.Read(b[:])
	return binary.LittleEndian.Uint64(b[:])
}

func (stock) ULID() (string, error) { return ulid.Make().String(), nil }

// Register makes the functions known on conn, the ones not pure drawing
// from src.
func Register(conn *sqlite3.SQLiteConn, src Source) error {
	for _, f := range []struct {
		name string
		impl any
		pure bool
	}{
		{"random", func() int64 { return random(src) }, false},
		{"randomblob", func(n any) ([]byte, error) { return randomBlob(src, n) }, false},
		{"gen_ulid", src.ULID, false},
		{"fs_fold", fold, true},
	} {
		if err := conn.RegisterFunc(f.name, f.impl, f.pure); err != nil {
			return err
		}
	}
	return nil
}

// FoldName is a file name or path as a Mac's disk compares it: composed
// (NFC) and case-folded by Unicode's full case folding, so names in either
// normalization and of any case that a Mac takes for one name fold alike.
// The bytes stored stay what the writer sent; only comparisons fold. It is
// SQL's fs_fold(), pure, so it may key an index: a change to x/text's
// Unicode version changes it.
func FoldName(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return cases.Fold().String(norm.NFC.String(s))
		}
	}
	return strings.ToLower(s)
}

// fold is fs_fold(x): NULL for NULL, a number as it is, and text or a blob
// folded as text.
func fold(v any) any {
	switch x := v.(type) {
	case string:
		return FoldName(x)
	case []byte:
		if x == nil {
			return nil
		}
		return FoldName(string(x))
	}
	return v
}

// sqliteMaxLength is SQLITE_MAX_LENGTH, the largest blob randomblob() may
// return.
const sqliteMaxLength = 1000000000

// random mirrors SQLite's randomFunc, including its exclusion of
// math.MinInt64.
func random(src Source) int64 {
	r := int64(src.Uint64())
	if r < 0 {
		r = -(r & math.MaxInt64)
	}
	return r
}

// randomBlob mirrors SQLite's randomBlob: the size is coerced like
// sqlite3_value_int64 and clamped to at least one byte.
func randomBlob(src Source, n any) ([]byte, error) {
	size := sqliteInt64(n)
	if size < 1 {
		size = 1
	}
	if size > sqliteMaxLength {
		return nil, errors.New("string or blob too big")
	}
	buf := make([]byte, size)
	if _, err := src.Read(buf); err != nil {
		return nil, err
	}
	return buf, nil
}

// sqliteInt64 converts a function argument the way sqlite3_value_int64
// does: reals saturate, text and blobs parse their leading integer.
func sqliteInt64(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case float64:
		switch {
		case x <= math.MinInt64:
			return math.MinInt64
		case x >= math.MaxInt64:
			return math.MaxInt64
		}
		return int64(x)
	case string:
		return atoi64(x)
	case []byte:
		return atoi64(string(x))
	}
	return 0
}

// atoi64 mirrors sqlite3Atoi64 as used by sqlite3_value_int64: leading
// whitespace and sign, then digits up to the first non-digit, saturating
// on overflow.
func atoi64(s string) int64 {
	i := 0
	for i < len(s) && strings.IndexByte(" \t\n\f\r\v", s[i]) >= 0 {
		i++
	}
	neg := false
	if i < len(s) && (s[i] == '-' || s[i] == '+') {
		neg = s[i] == '-'
		i++
	}
	var u uint64
	overflow := false
	for ; i < len(s) && s[i] >= '0' && s[i] <= '9'; i++ {
		d := uint64(s[i] - '0')
		if u > (math.MaxUint64-d)/10 {
			overflow = true
			continue
		}
		u = u*10 + d
	}
	switch {
	case neg && (overflow || u >= 1<<63):
		return math.MinInt64
	case neg:
		return -int64(u)
	case overflow || u > math.MaxInt64:
		return math.MaxInt64
	}
	return int64(u)
}

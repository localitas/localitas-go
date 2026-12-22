package client

import (
	"bytes"
	"database/sql/driver"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"time"

	"gopkg.in/yaml.v3"
)

// SQLKind is which SQL scalar a SQLValue holds.
type SQLKind uint8

const (
	SQLKindNull SQLKind = iota
	SQLKindInt
	SQLKindReal
	SQLKindText
	SQLKindBlob
	SQLKindBool
	SQLKindTime
)

// SQLValue is one SQL scalar as a column holds it and the data API carries
// it: NULL, an integer, a real, text, a blob, a boolean or a time. Its zero
// value is NULL.
//
// On the wire its JSON names its storage class, as SQLite types each value
// on its own whatever its column declares: null; an integer, a number with
// no point or exponent, every digit of an int64 kept; a real, a number that
// always has one ("2.0", "-0.0"), or {"real": "Infinity"} ("-Infinity",
// "NaN") for one JSON has no number for; text, a string; a blob, {"base64": ...}
// (standard encoding), every byte kept; a boolean; a time, RFC 3339 text.
// A JSON number decodes as an integer when it is one in range, otherwise as
// a real, and as text when no float64 holds it. It binds as a statement
// argument (driver.Valuer) and scans from a column (sql.Scanner).
type SQLValue struct {
	kind SQLKind
	i    int64
	f    float64
	s    string
	t    time.Time
}

func SQLNull() SQLValue            { return SQLValue{} }
func SQLInt(i int64) SQLValue      { return SQLValue{kind: SQLKindInt, i: i} }
func SQLReal(f float64) SQLValue   { return SQLValue{kind: SQLKindReal, f: f} }
func SQLText(s string) SQLValue    { return SQLValue{kind: SQLKindText, s: s} }
func SQLBlob(b []byte) SQLValue    { return SQLValue{kind: SQLKindBlob, s: string(b)} }
func SQLTime(t time.Time) SQLValue { return SQLValue{kind: SQLKindTime, t: t} }

func SQLBool(b bool) SQLValue {
	v := SQLValue{kind: SQLKindBool}
	if b {
		v.i = 1
	}
	return v
}

func (v SQLValue) Kind() SQLKind { return v.kind }

func (v SQLValue) IsNull() bool { return v.kind == SQLKindNull }

// Int64 is the value when it is an integer.
func (v SQLValue) Int64() (int64, bool) { return v.i, v.kind == SQLKindInt }

// Float64 is the value when it is a real or an integer.
func (v SQLValue) Float64() (float64, bool) {
	switch v.kind {
	case SQLKindReal:
		return v.f, true
	case SQLKindInt:
		return float64(v.i), true
	}
	return 0, false
}

// Text is the value when it is text or a blob.
func (v SQLValue) Text() (string, bool) {
	return v.s, v.kind == SQLKindText || v.kind == SQLKindBlob
}

// Bytes is the value when it is a blob.
func (v SQLValue) Bytes() ([]byte, bool) {
	if v.kind != SQLKindBlob {
		return nil, false
	}
	return []byte(v.s), true
}

// Bool is the value when it is a boolean.
func (v SQLValue) Bool() (bool, bool) { return v.i != 0, v.kind == SQLKindBool }

// Time is the value when it is a time.
func (v SQLValue) Time() (time.Time, bool) { return v.t, v.kind == SQLKindTime }

// String is the value as text: empty for NULL, numbers as Go prints them.
func (v SQLValue) String() string {
	switch v.kind {
	case SQLKindInt:
		return strconv.FormatInt(v.i, 10)
	case SQLKindReal:
		return strconv.FormatFloat(v.f, 'g', -1, 64)
	case SQLKindText, SQLKindBlob:
		return v.s
	case SQLKindBool:
		return strconv.FormatBool(v.i != 0)
	case SQLKindTime:
		return v.t.String()
	}
	return ""
}

// sqlBlobJSON is a blob on the wire.
type sqlBlobJSON struct {
	Base64 *string `json:"base64" yaml:"base64"`
}

// sqlTaggedJSON is a value JSON has no scalar for: a blob, or a real that
// is no number (an infinity, NaN).
type sqlTaggedJSON struct {
	Base64 *string `json:"base64,omitempty"`
	Real   *string `json:"real,omitempty"`
}

// The names of the reals that are no JSON number, as Postgres writes them.
const (
	sqlInfinity    = "Infinity"
	sqlNegInfinity = "-Infinity"
	sqlNaN         = "NaN"
)

// nonFinite is the name of f when it is no number JSON holds.
func nonFinite(f float64) (string, bool) {
	switch {
	case math.IsInf(f, 1):
		return sqlInfinity, true
	case math.IsInf(f, -1):
		return sqlNegInfinity, true
	case math.IsNaN(f):
		return sqlNaN, true
	}
	return "", false
}

// MarshalJSON writes text unescaped: the encoder escapes HTML in it as it
// escapes any string, so the value is written as the scalar itself would be.
// A real JSON has no number for is {"real": "Infinity"}, "-Infinity" or
// "NaN": a string would be taken for text.
func (v SQLValue) MarshalJSON() ([]byte, error) {
	switch v.kind {
	case SQLKindInt:
		return strconv.AppendInt(nil, v.i, 10), nil
	case SQLKindReal:
		if name, ok := nonFinite(v.f); ok {
			return json.Marshal(sqlTaggedJSON{Real: &name})
		}
		b, err := json.Marshal(v.f)
		if err != nil {
			return nil, err
		}
		if !bytes.ContainsAny(b, ".eE") {
			b = append(b, ".0"...)
		}
		return b, nil
	case SQLKindText:
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(v.s); err != nil {
			return nil, err
		}
		return bytes.TrimSuffix(buf.Bytes(), []byte{'\n'}), nil
	case SQLKindBlob:
		s := base64.StdEncoding.EncodeToString([]byte(v.s))
		return json.Marshal(sqlBlobJSON{Base64: &s})
	case SQLKindBool:
		return strconv.AppendBool(nil, v.i != 0), nil
	case SQLKindTime:
		return v.t.MarshalJSON()
	}
	return []byte("null"), nil
}

func (v *SQLValue) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	switch {
	case len(b) == 0:
		return fmt.Errorf("an empty SQL value")
	case string(b) == "null":
		*v = SQLNull()
	case string(b) == "true":
		*v = SQLBool(true)
	case string(b) == "false":
		*v = SQLBool(false)
	case b[0] == '"':
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*v = SQLText(s)
	case b[0] == '{':
		var tagged sqlTaggedJSON
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&tagged); err != nil || (tagged.Base64 == nil) == (tagged.Real == nil) {
			return fmt.Errorf("an object SQL value is a blob, {\"base64\": ...}, or a real JSON has no number for, {\"real\": \"Infinity\"}, not %s", b)
		}
		if tagged.Real != nil {
			switch *tagged.Real {
			case sqlInfinity:
				*v = SQLReal(math.Inf(1))
			case sqlNegInfinity:
				*v = SQLReal(math.Inf(-1))
			case sqlNaN:
				*v = SQLReal(math.NaN())
			default:
				return fmt.Errorf("a real JSON has no number for is %q, %q or %q, not %q", sqlInfinity, sqlNegInfinity, sqlNaN, *tagged.Real)
			}
			return nil
		}
		raw, err := base64.StdEncoding.DecodeString(*tagged.Base64)
		if err != nil {
			return fmt.Errorf("a blob's base64: %w", err)
		}
		*v = SQLBlob(raw)
	case string(b) == "-0":
		// No integer is negative zero: "-0" is the real, as a JSON encoder
		// that writes a whole real without its point writes -0.0.
		*v = SQLReal(math.Copysign(0, -1))
	case b[0] == '-' || (b[0] >= '0' && b[0] <= '9'):
		n := json.Number(b)
		if i, err := n.Int64(); err == nil {
			*v = SQLInt(i)
		} else if f, err := n.Float64(); err == nil {
			*v = SQLReal(f)
		} else {
			*v = SQLText(n.String())
		}
	default:
		return fmt.Errorf("a SQL value is null, a number, a string or a boolean, not %s", b)
	}
	return nil
}

// MarshalYAML is the value as its JSON is: a real always with a point or
// exponent (an infinity YAML's .inf), a blob as {base64: ...}.
func (v SQLValue) MarshalYAML() (any, error) {
	switch v.kind {
	case SQLKindInt:
		return v.i, nil
	case SQLKindReal:
		if _, ok := nonFinite(v.f); ok {
			return v.f, nil
		}
		b, err := v.MarshalJSON()
		if err != nil {
			return nil, err
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!float", Value: string(b)}, nil
	case SQLKindText:
		return v.s, nil
	case SQLKindBlob:
		s := base64.StdEncoding.EncodeToString([]byte(v.s))
		return sqlBlobJSON{Base64: &s}, nil
	case SQLKindBool:
		return v.i != 0, nil
	case SQLKindTime:
		return v.t, nil
	}
	return nil, nil
}

// Scan takes a column's value as a database/sql driver gives it.
func (v *SQLValue) Scan(src any) error {
	switch x := src.(type) {
	case nil:
		*v = SQLNull()
	case int64:
		*v = SQLInt(x)
	case float64:
		*v = SQLReal(x)
	case bool:
		*v = SQLBool(x)
	case []byte:
		*v = SQLBlob(x)
	case string:
		*v = SQLText(x)
	case time.Time:
		*v = SQLTime(x)
	default:
		return fmt.Errorf("a SQL value cannot be a %T", src)
	}
	return nil
}

// Value binds the value as the driver value of its kind.
func (v SQLValue) Value() (driver.Value, error) {
	switch v.kind {
	case SQLKindInt:
		return v.i, nil
	case SQLKindReal:
		return v.f, nil
	case SQLKindText:
		return v.s, nil
	case SQLKindBlob:
		return []byte(v.s), nil
	case SQLKindBool:
		return v.i != 0, nil
	case SQLKindTime:
		return v.t, nil
	}
	return nil, nil
}

// sqlArgs is args as the data API binds them: a []byte a blob and a float a
// real, which plain JSON writes as base64 text and, when whole, as an
// integer. A nil []byte is NULL, as database/sql binds it.
func sqlArgs(args []any) []any {
	if len(args) == 0 {
		return args
	}
	out := make([]any, len(args))
	for i, a := range args {
		switch x := a.(type) {
		case []byte:
			if x == nil {
				out[i] = SQLNull()
			} else {
				out[i] = SQLBlob(x)
			}
		case float64:
			out[i] = SQLReal(x)
		case float32:
			out[i] = SQLReal(float64(x))
		default:
			out[i] = a
		}
	}
	return out
}

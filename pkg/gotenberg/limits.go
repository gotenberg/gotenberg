package gotenberg

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/labstack/gommon/bytes"
	flag "github.com/spf13/pflag"
)

const (
	// noLimit is the value of a [LimitFlag] that sets no limit.
	noLimit = "none"

	// autoValue is the value of a flag Gotenberg works out itself.
	autoValue = "auto"
)

// megapixel is the number of pixels of the MP unit.
const megapixel = 1_000_000

// LimitUnit is what a [LimitFlag] counts.
type LimitUnit string

const (
	// SizeLimit counts bytes: 50MB and 1.5GB count in thousands, 256MiB and
	// 1GiB in 1024s, and a bare number is a number of bytes.
	SizeLimit LimitUnit = "size"

	// PixelLimit counts pixels: 100MP is 100 million, and a bare number is a
	// number of pixels.
	PixelLimit LimitUnit = "pixels"

	// CountLimit counts whatever the flag names, as a whole number.
	CountLimit LimitUnit = "count"
)

// LimitFlag describes a flag that holds a limit: a number with its unit, none
// when there is no limit, or auto when Gotenberg works it out. See
// [AddLimitFlag].
type LimitFlag struct {
	// Unit is what the limit counts.
	Unit LimitUnit

	// Default is the default, written as an operator would.
	Default string

	// AllowNone accepts none, and 0 as another way to write it.
	AllowNone bool

	// AllowAuto accepts auto. Without AllowNone and Min, 0 stands for it.
	AllowAuto bool

	// AllowNegative reads a negative number as 0, with a warning.
	AllowNegative bool

	// Min, when positive, is the smallest value.
	Min int64

	// Max, when positive, is the largest value.
	Max int64
}

// Limit is the value of a [LimitFlag]. The zero value sets no limit.
type Limit struct {
	// Value is the limit, or 0 without one and when Auto is true.
	Value int64

	// Auto tells that Gotenberg works the limit out.
	Auto bool

	unit LimitUnit
	text string
}

// NewLimit returns the limit of value in unit. 0 sets no limit.
func NewLimit(unit LimitUnit, value int64) Limit {
	if value == 0 {
		return Limit{unit: unit, text: noLimit}
	}

	return Limit{Value: value, unit: unit, text: strconv.FormatInt(value, 10)}
}

// String returns the limit as the operator wrote it, for a message that
// repeats it.
func (l Limit) String() string {
	switch {
	case l.unit == SizeLimit && isDigits(l.text):
		return l.text + " bytes"
	case l.unit == PixelLimit && isDigits(l.text):
		return l.text + " pixels"
	case l.text == "":
		return noLimit
	default:
		return l.text
	}
}

// Format writes n in the units of the limit, rounded up, so that an operator
// who sets the limit to the result lets n through.
func (l Limit) Format(n int64) string {
	switch l.unit {
	case PixelLimit:
		if n < megapixel {
			return strconv.FormatInt(n, 10)
		}
		return formatUp(n, megapixel) + "MP"
	case SizeLimit:
		step, suffix := int64(1000), "B"
		if strings.Contains(strings.ToLower(l.text), "i") {
			step, suffix = 1024, "iB"
		}

		unit, name := int64(1), ""
		for _, prefix := range []string{"K", "M", "G", "T"} {
			if n/unit < step {
				break
			}
			unit *= step
			name = prefix
		}
		if name == "" {
			return strconv.FormatInt(n, 10) + "B"
		}

		return formatUp(n, unit) + name + suffix
	case CountLimit:
	}

	return strconv.FormatInt(n, 10)
}

// formatUp writes n in units of unit, rounded up to one decimal under 10
// units, and to a whole number above.
func formatUp(n, unit int64) string {
	value := float64(n) / float64(unit)
	if value < 10 {
		value = math.Ceil(value*10) / 10
	} else {
		value = math.Ceil(value)
	}

	return strconv.FormatFloat(value, 'f', -1, 64)
}

// limitValue is the [flag.Value] of a [LimitFlag].
type limitValue struct {
	spec  LimitFlag
	limit Limit

	// notice tells the operator what a value that still works should become.
	// See [ParsedFlags.WarnDeprecated].
	notice string
}

// AddLimitFlag adds a flag that holds a limit to fs. Read it with
// [ParsedFlags.MustLimit].
//
// It panics if spec refuses its own default.
func AddLimitFlag(fs *flag.FlagSet, name string, spec LimitFlag, usage string) {
	value := &limitValue{spec: spec}

	err := value.Set(spec.Default)
	if err != nil {
		panic(fmt.Errorf("default of --%s: %w", name, err))
	}

	fs.Var(value, name, usage)
}

// MustLimit returns the value of the [LimitFlag] given by name.
// It panics if there is none.
func (f *ParsedFlags) MustLimit(name string) Limit {
	fl := f.Lookup(name)
	if fl == nil {
		panic(fmt.Errorf("flag accessed but not defined: %s", name))
	}

	value, ok := fl.Value.(*limitValue)
	if !ok {
		panic(fmt.Errorf("trying to get a limit from the flag %s of type %s", name, fl.Value.Type()))
	}

	return value.limit
}

// String returns the limit as written.
func (v *limitValue) String() string {
	if v == nil {
		return ""
	}

	return v.limit.text
}

// Type returns what the limit counts, which --help shows beside the flag.
func (v *limitValue) Type() string {
	return string(v.spec.Unit)
}

// Set reads a limit. An empty size is the default, as an unset variable of a
// Compose file gives.
func (v *limitValue) Set(text string) error {
	if text == "" && v.spec.Unit == SizeLimit {
		text = v.spec.Default
	}

	limit := Limit{unit: v.spec.Unit, text: text}

	switch strings.ToLower(text) {
	case noLimit:
		if !v.spec.AllowNone {
			return fmt.Errorf("this limit cannot be turned off; %s", v.example(true))
		}
		v.limit, v.notice = limit, ""
		return nil
	case autoValue:
		if !v.spec.AllowAuto {
			return fmt.Errorf("this limit has no automatic value; %s", v.example(false))
		}
		limit.Auto = true
		v.limit, v.notice = limit, ""
		return nil
	}

	n, err := parseLimit(v.spec.Unit, text)
	if err != nil {
		if errors.Is(err, errOtherUnit) {
			return fmt.Errorf("%w; %s", err, v.example(false))
		}
		return errors.New(v.example(false))
	}

	if n < 0 && !v.spec.AllowNegative {
		return fmt.Errorf("a limit cannot be negative; %s", v.example(false))
	}
	if v.spec.Min > 0 && n < v.spec.Min {
		return fmt.Errorf("%s is under the smallest value, %s; %s", text, v.smallest(), v.example(false))
	}
	if v.spec.Max > 0 && n > v.spec.Max {
		return fmt.Errorf("%s is over the largest value, %s", text, v.largest())
	}

	var notice string
	switch {
	case n > 0:
		limit.Value = n
		if v.spec.Unit == SizeLimit && n < 1_000_000 && isDigits(text) {
			notice = fmt.Sprintf("%s is read as %s bytes; write %sMB for megabytes", text, text, text)
		}
	case v.spec.AllowNone:
		if n < 0 {
			notice = fmt.Sprintf("%s means no limit; write %s, as the next major version of Gotenberg refuses a negative limit", text, noLimit)
		}
	case v.spec.AllowAuto:
		limit.Auto = true
		if n < 0 {
			notice = fmt.Sprintf("%s means %s; remove it, or write %s, as the next major version of Gotenberg refuses a negative limit", text, autoValue, autoValue)
		}
	default:
		limit.Value, err = parseLimit(v.spec.Unit, v.spec.Default)
		if err != nil {
			return fmt.Errorf("read the default %s: %w", v.spec.Default, err)
		}
		limit.text = v.spec.Default
		notice = fmt.Sprintf("%s means the default, %s: remove it, or write %s, as the next major version of Gotenberg refuses %s", text, v.spec.Default, v.spec.Default, text)
	}

	v.limit, v.notice = limit, notice

	return nil
}

// example tells what to write, with the largest value when withMax is true.
func (v *limitValue) example(withMax bool) string {
	var b strings.Builder

	switch v.spec.Unit {
	case SizeLimit:
		b.WriteString("give a size such as 50MB or 1GiB")
	case PixelLimit:
		b.WriteString("give a number of pixels such as 100MP (100 million)")
	case CountLimit:
		if v.spec.Min > 0 && v.spec.Max > 0 {
			fmt.Fprintf(&b, "give a whole number from %d to %d", v.spec.Min, v.spec.Max)
			withMax = false
		} else {
			b.WriteString("give a whole number such as 10")
		}
	}

	if withMax && v.spec.Max > 0 {
		b.WriteString(", at most " + v.largest())
	}
	if v.spec.AllowNone {
		b.WriteString(", or " + noLimit + " for no limit")
	}
	if v.spec.AllowAuto {
		b.WriteString(", or " + autoValue + " to let Gotenberg work it out")
	}

	return b.String()
}

// largest writes the largest value, rounded down.
func (v *limitValue) largest() string {
	if v.spec.Unit == PixelLimit {
		return strconv.FormatInt(v.spec.Max/megapixel, 10) + "MP"
	}
	if v.spec.Unit == SizeLimit && v.spec.Max%(1<<30) == 0 {
		return strconv.FormatInt(v.spec.Max>>30, 10) + "GiB"
	}

	return strconv.FormatInt(v.spec.Max, 10)
}

// smallest writes the least value the flag takes.
func (v *limitValue) smallest() string {
	if v.spec.Unit == SizeLimit {
		return FormatMemory(uint64(v.spec.Min)) //nolint:gosec // never negative.
	}

	return strconv.FormatInt(v.spec.Min, 10)
}

// errOtherUnit is returned, with the units as its text, for a limit written in
// the unit of another kind of limit.
var errOtherUnit = errors.New("wrong unit")

// otherUnitError tells which unit a limit was written in. It matches
// [errOtherUnit].
type otherUnitError string

// Error implements the error interface.
func (e otherUnitError) Error() string { return string(e) }

// Is reports whether target is [errOtherUnit].
func (e otherUnitError) Is(target error) bool { return target == errOtherUnit }

// megapixels matches a number of pixels such as 100MP or 12.5MP.
var megapixels = regexp.MustCompile(`(?i)^(-?\d+(?:\.\d+)?)\s?MP$`)

// parseLimit reads text, a number in unit.
func parseLimit(unit LimitUnit, text string) (int64, error) {
	mp := megapixels.FindStringSubmatch(text)

	switch unit {
	case SizeLimit:
		if mp != nil {
			return 0, otherUnitError("this limit is a size, not a number of pixels")
		}

		n, err := bytes.Parse(text)
		if err != nil {
			return 0, fmt.Errorf("parse size: %w", err)
		}

		return n, nil
	case PixelLimit:
		if mp != nil {
			value, err := strconv.ParseFloat(mp[1], 64)
			if err != nil {
				return 0, fmt.Errorf("parse megapixels: %w", err)
			}

			return int64(math.Round(min(value, math.MaxInt64/(2*megapixel)) * megapixel)), nil
		}
	case CountLimit:
	}

	n, err := strconv.ParseInt(text, 0, 64)
	if err == nil {
		return n, nil
	}

	_, sizeErr := bytes.Parse(text)
	if unit == PixelLimit && sizeErr == nil && !isDigits(text) {
		return 0, otherUnitError("this limit counts pixels, not bytes")
	}

	return 0, fmt.Errorf("parse whole number: %w", err)
}

// isDigits reports whether text is a bare number.
func isDigits(text string) bool {
	return text != "" && strings.Trim(text, "0123456789") == ""
}

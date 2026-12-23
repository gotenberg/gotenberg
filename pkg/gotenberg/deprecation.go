package gotenberg

import (
	"context"
	"fmt"
	"log/slog"

	flag "github.com/spf13/pflag"
)

// deprecationAnnotation is the pflag annotation that holds what replaces a
// deprecated flag.
const deprecationAnnotation = "gotenberg_deprecated"

// DeprecateFlag marks the flag of fs given by name as deprecated: its usage
// says so, and [ParsedFlags.WarnDeprecated] warns when the operator sets it.
// replacement completes "use ... instead", and names the new flag and its
// environment variable, see [FlagAndEnvVar].
//
// It stands in for pflag's MarkDeprecated, which prints a raw line on standard
// error, and nothing at all for a list flag set by its environment variable:
// [ApplyEnvOverrides] replaces the values of a list without going through
// [flag.FlagSet.Set].
//
// It panics if fs has no such flag.
func DeprecateFlag(fs *flag.FlagSet, name, replacement string) {
	err := fs.SetAnnotation(name, deprecationAnnotation, []string{replacement})
	if err != nil {
		panic(err)
	}

	f := fs.Lookup(name)
	f.Usage = fmt.Sprintf("Deprecated, use %s instead. %s", replacement, f.Usage)
}

// FlagAndEnvVar returns how a message names a flag: with its environment
// variable, such as "--log-level (LOG_LEVEL)".
func FlagAndEnvVar(name string) string {
	return fmt.Sprintf("--%s (%s)", name, EnvVarName(name))
}

// WarnDeprecated logs one warning per flag marked with [DeprecateFlag] that
// the operator set, on the command line or by its environment variable, to
// something other than its default. Compose files often spell every default
// out, and those need no change to behave the same.
func (f *ParsedFlags) WarnDeprecated(ctx context.Context, logger *slog.Logger) {
	f.VisitAll(func(fl *flag.Flag) {
		replacement, deprecated := fl.Annotations[deprecationAnnotation]
		if !deprecated || !differsFromDefault(fl) {
			return
		}

		logger.WarnContext(ctx,
			fmt.Sprintf("%s is deprecated and will be removed in the next major version of Gotenberg; use %s instead", FlagAndEnvVar(fl.Name), replacement[0]),
			slog.String("flag", "--"+fl.Name),
			slog.String("env", EnvVarName(fl.Name)),
		)
	})
}

// differsFromDefault reports whether f holds another value than its default.
func differsFromDefault(f *flag.Flag) bool {
	list, ok := f.Value.(flag.SliceValue)
	if ok && isEmptyList(list.GetSlice()) {
		// An empty environment variable leaves one empty item in the list.
		return f.DefValue != "[]"
	}

	return f.Value.String() != f.DefValue
}

// isEmptyList reports whether values holds nothing but empty strings.
func isEmptyList(values []string) bool {
	for _, value := range values {
		if value != "" {
			return false
		}
	}

	return true
}

package gotenberg

import (
	"context"
	"fmt"
	"log/slog"

	flag "github.com/spf13/pflag"
)

// deprecationAnnotation is the pflag annotation that holds what to do about a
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
	deprecateFlag(fs, name, fmt.Sprintf("use %s instead", replacement))
}

// DeprecateFlagWithoutReplacement does what [DeprecateFlag] does for a flag
// nothing replaces. outcome is a clause that tells what happens without it,
// such as "the startup summary always shows the banner".
//
// It panics if fs has no such flag.
func DeprecateFlagWithoutReplacement(fs *flag.FlagSet, name, outcome string) {
	deprecateFlag(fs, name, outcome)
}

// deprecateFlag marks a flag as deprecated, with what to do about it.
func deprecateFlag(fs *flag.FlagSet, name, advice string) {
	err := fs.SetAnnotation(name, deprecationAnnotation, []string{advice})
	if err != nil {
		panic(err)
	}

	f := fs.Lookup(name)
	f.Usage = fmt.Sprintf("Deprecated, %s. %s", advice, f.Usage)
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
//
// It also logs one warning per [LimitFlag] whose value works but should be
// written another way, such as a negative number for no limit.
func (f *ParsedFlags) WarnDeprecated(ctx context.Context, logger *slog.Logger) {
	f.VisitAll(func(fl *flag.Flag) {
		limit, ok := fl.Value.(*limitValue)
		if ok && limit.notice != "" {
			logger.WarnContext(ctx,
				fmt.Sprintf("%s: %s", FlagAndEnvVar(fl.Name), limit.notice),
				slog.String("flag", "--"+fl.Name),
				slog.String("env", EnvVarName(fl.Name)),
			)
		}

		advice, deprecated := fl.Annotations[deprecationAnnotation]
		if !deprecated || !differsFromDefault(fl) || f.saysTheSame(fl) {
			return
		}

		logger.WarnContext(ctx,
			fmt.Sprintf("%s is deprecated and will be removed in the next major version of Gotenberg; %s", FlagAndEnvVar(fl.Name), advice[0]),
			slog.String("flag", "--"+fl.Name),
			slog.String("env", EnvVarName(fl.Name)),
		)
	})
}

// saysTheSame reports whether fl, a deprecated flag, repeats what its
// replacement says already. The Cloud Run images set both, so that a format
// the operator picks keeps the Google Cloud field names.
func (f *ParsedFlags) saysTheSame(fl *flag.Flag) bool {
	format := f.Lookup(stdFormatFlag)

	return fl.Name == gcpFieldsFlag && format != nil && format.Value.String() == GcpLoggingFormat && fl.Value.String() == "true"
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

package gotenberg

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/dlclark/regexp2/v2"
	"github.com/labstack/gommon/bytes"
	flag "github.com/spf13/pflag"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg/internal/log"
)

// ParsedFlags wraps a [flag.FlagSet] so that retrieving the typed values is
// easier.
type ParsedFlags struct {
	*flag.FlagSet
}

// MustString returns the string value of a flag given by name.
// It panics if an error occurs.
func (f *ParsedFlags) MustString(name string) string {
	val, err := f.GetString(name)
	if err != nil {
		panic(err)
	}

	return val
}

// MustStringSlice returns the string slice value of a flag given by name.
// It panics if an error occurs.
func (f *ParsedFlags) MustStringSlice(name string) []string {
	val, err := f.GetStringSlice(name)
	if err != nil {
		panic(err)
	}

	return val
}

// MustBool returns the boolean value of a flag given by name.
// It panics if an error occurs.
func (f *ParsedFlags) MustBool(name string) bool {
	val, err := f.GetBool(name)
	if err != nil {
		panic(err)
	}

	return val
}

// MustInt64 returns the int64 value of a flag given by name.
// It panics if an error occurs.
func (f *ParsedFlags) MustInt64(name string) int64 {
	val, err := f.GetInt64(name)
	if err != nil {
		panic(err)
	}

	return val
}

// MustInt returns the int value of a flag given by name.
// It panics if an error occurs.
func (f *ParsedFlags) MustInt(name string) int {
	val, err := f.GetInt(name)
	if err != nil {
		panic(err)
	}

	return val
}

// MustDuration returns the time.Duration value of a flag given by name.
// It panics if an error occurs.
func (f *ParsedFlags) MustDuration(name string) time.Duration {
	val, err := f.GetDuration(name)
	if err != nil {
		panic(err)
	}

	return val
}

// MustHumanReadableBytes returns the human-readable bytes string of a string
// flag given by name. A limit is better held by a [LimitFlag], which refuses a
// bad value when the flags are parsed.
// It panics if an error occurs.
func (f *ParsedFlags) MustHumanReadableBytes(name string) int64 {
	val, err := f.GetString(name)
	if err != nil {
		panic(err)
	}

	if val == "" {
		return 0
	}

	b, err := bytes.Parse(val)
	if err != nil {
		panic(err)
	}

	return b
}

// PatternMatchTimeout bounds a single match against an operator-supplied
// allow-list or deny-list pattern.
//
// regexp2 backtracks, and the strings matched against these patterns are
// client-controlled: a request URL, a CONNECT host. A pattern that backtracks
// catastrophically would otherwise burn a core for as long as the caller's
// deadline allows, which is --api-timeout (env API_TIMEOUT), 30 seconds by
// default. The ceiling mirrors the one the Chromium module already applies to
// the per-request extraHttpHeaders scope pattern.
//
// [ParsedFlags.RegexpSlice] stamps this onto every pattern it compiles, which
// is how the production lists are built. Patterns compiled any other way keep
// regexp2's default of math.MaxInt64, which it treats as no timeout at all, so
// a hand-built slice must set this itself before reaching
// [OutboundPolicy.Decide].
//
// The ceiling is wall-clock. Match through [MatchPattern] rather than calling
// regexp2 directly: a match that never approaches the ceiling still aborts if
// the process loses the CPU at the wrong moment.
const PatternMatchTimeout = 250 * time.Millisecond

// MustRegexpSlice does what [ParsedFlags.RegexpSlice] does, and panics if an
// error occurs.
func (f *ParsedFlags) MustRegexpSlice(name string) []*regexp2.Regexp {
	regexps, err := f.RegexpSlice(name)
	if err != nil {
		panic(err)
	}

	return regexps
}

// RegexpSlice returns a slice of compiled regular expressions from a
// string-slice flag given by name. Empty strings are skipped. It returns an
// error naming the flag, its environment variable and the first entry that is
// no regular expression, and panics if there is no such flag.
//
// Every allow-list and deny-list in Gotenberg is read through this method, so
// it is also where allow-list patterns are audited. See [AuditAllowList].
//
// The returned expressions carry [PatternMatchTimeout] and are safe to match
// on concurrently: callers must not compile a private copy per match.
func (f *ParsedFlags) RegexpSlice(name string) ([]*regexp2.Regexp, error) {
	vals := f.MustStringSlice(name)

	f.warnRiskyAllowList(name, vals)

	var regexps []*regexp2.Regexp
	for i, val := range vals {
		if val == "" {
			continue
		}

		re, err := regexp2.Compile(val, regexp2.None)
		if err != nil {
			return nil, fmt.Errorf(`%s entry %d '%s' is not a regular expression, give one such as ^https?://example\.com(:|/|$): %w`, FlagAndEnvVar(name), i+1, val, err)
		}
		re.MatchTimeout = PatternMatchTimeout

		regexps = append(regexps, re)
	}

	return regexps, nil
}

// allowListFlagSuffix identifies the flags whose patterns grant an IP-check
// bypass. Deny-lists are never audited: they always apply, cannot be bypassed,
// and a loose deny-list is safe rather than dangerous.
const allowListFlagSuffix = "-allow-list"

// warnRiskyAllowList logs one warning per allow-list entry that matches more
// URLs than its author is likely to intend.
//
// It warns and never fails: operators depend on loose patterns today, and
// rejecting them at startup would break running deployments.
func (f *ParsedFlags) warnRiskyAllowList(name string, vals []string) {
	if !strings.HasSuffix(name, allowListFlagSuffix) {
		return
	}

	findings := AuditAllowList(vals)
	if len(findings) == 0 {
		return
	}

	// The logger is nil until the entry point initializes it, which happens
	// before any module is provisioned. Tests and embedders that call this
	// method directly get no logger, and must not panic for it.
	logger := log.Logger()
	if logger == nil {
		return
	}

	for _, finding := range findings {
		// Provision has no context.Context to propagate, so the trace-aware
		// logging convention is satisfied with a background context.
		logger.WarnContext(
			context.Background(),
			f.allowListWarning(name, finding),
			slog.String("flag", "--"+name),
			slog.String("env", EnvVarName(name)),
			slog.Int("entry", finding.Index+1),
			slog.String("reason", string(finding.Risk)),
		)
	}
}

// allowListWarning builds the operator-facing message for a finding. It names
// the flag and its environment variable, and, when they exist, the IP-check
// flags the entry silently disables.
func (f *ParsedFlags) allowListWarning(name string, finding AllowListFinding) string {
	var b strings.Builder

	// Print the pattern raw rather than quoted: %q escapes every backslash, so
	// the operator would not recognize the value they set.
	fmt.Fprintf(&b, "--%s (%s) entry %d '%s' ", name, EnvVarName(name), finding.Index+1, finding.Pattern)

	switch finding.Risk {
	case AllowListRiskUnanchored:
		b.WriteString("is not anchored with ^, so it matches anywhere in the URL and a URL such as http://attacker.example/?u=trusted.example.com passes. ")
	case AllowListRiskUnanchoredBranch:
		b.WriteString("has an alternation branch that is not anchored with ^, and that branch matches anywhere in the URL. ")
	case AllowListRiskCatchAll:
		b.WriteString("matches every URL. ")
	case AllowListRiskOpenHost:
		b.WriteString("does not terminate the host, so it also matches suffix hosts such as http://trusted.example.com.attacker.example/. ")
	}

	b.WriteString(f.bypassSentence(name))

	switch finding.Risk {
	case AllowListRiskUnanchored, AllowListRiskUnanchoredBranch:
		b.WriteString("Anchor every branch with ^ and end the host with /, :, or $.")
	case AllowListRiskCatchAll:
		b.WriteString("Restrict the entry to the hosts you trust, or unset the flag.")
	case AllowListRiskOpenHost:
		b.WriteString("End the host with /, :, $, or a group such as (:|/|$).")
	}

	return b.String()
}

// bypassSentence names the IP-check flags an allow-list match skips, when the
// module registers them.
func (f *ParsedFlags) bypassSentence(name string) string {
	prefix := strings.TrimSuffix(name, allowListFlagSuffix)

	private, public := prefix+"-deny-private-ips", prefix+"-deny-public-ips"
	if f.Lookup(private) == nil || f.Lookup(public) == nil {
		return "A URL that matches the allow-list skips the private and public IP checks. "
	}

	return fmt.Sprintf(
		"A URL that matches the allow-list skips --%s (%s) and --%s (%s). ",
		private, EnvVarName(private), public, EnvVarName(public),
	)
}

// EnvVarName returns the environment variable that overrides the flag given by
// name. [ApplyEnvOverrides] derives the same name, so operator-facing messages
// can name both without drifting.
func EnvVarName(name string) string {
	return strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
}

// ParseCommandLine parses the command line arguments args into fs. For a value
// that does not parse, it returns an error naming the flag, its environment
// variable, the value and what to write. It returns [flag.ErrHelp], once fs
// printed its usage, when args ask for help.
func ParseCommandLine(fs *flag.FlagSet, args []string) error {
	err := fs.Parse(args)
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return err
	}

	var invalid *flag.InvalidValueError
	if errors.As(err, &invalid) {
		return fmt.Errorf("invalid value '%s' for %s: %w", invalid.GetValue(), FlagAndEnvVar(invalid.GetFlag().Name), invalid.Unwrap())
	}

	var missing *flag.ValueRequiredError
	if errors.As(err, &missing) {
		return fmt.Errorf("%w (%s)", err, EnvVarName(missing.GetFlag().Name))
	}

	return fmt.Errorf("%w; --help lists the flags", err)
}

// ApplyEnvOverrides sets every flag of fs whose environment variable, see
// [EnvVarName], is set. The environment wins over the command line. A slice
// flag takes the comma-separated values in place of its current ones, rather
// than appending to them as pflag does. It returns an error naming the
// variable of the first value that does not parse.
func ApplyEnvOverrides(fs *flag.FlagSet) error {
	var err error

	fs.VisitAll(func(f *flag.Flag) {
		if err != nil {
			return
		}

		envName := EnvVarName(f.Name)
		val, ok := os.LookupEnv(envName)
		if !ok {
			return
		}

		var setErr error
		sliceVal, ok := f.Value.(flag.SliceValue)
		if ok {
			setErr = sliceVal.Replace(strings.Split(val, ","))
			f.Changed = true
		} else {
			setErr = fs.Set(f.Name, val)
		}

		if setErr != nil {
			// pflag names the flag and the value again.
			var invalid *flag.InvalidValueError
			if errors.As(setErr, &invalid) {
				setErr = invalid.Unwrap()
			}
			err = fmt.Errorf("invalid value '%s' for %s: %w", val, FlagAndEnvVar(f.Name), setErr)
		}
	})

	return err
}

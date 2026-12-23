package gotenberg

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	flag "github.com/spf13/pflag"
)

// disableFlag is the flag that turns features off.
const disableFlag = "api-disable"

// Feature is what an operator turns off with --api-disable (API_DISABLE).
type Feature string

const (
	// FeatureChromium is Chromium, its process and its routes.
	FeatureChromium Feature = "chromium"

	// FeatureLibreOffice is LibreOffice, its process and its routes.
	FeatureLibreOffice Feature = "libreoffice"

	// FeatureConvert is the conversion of documents without LibreOffice. No
	// module provides it, so turning it off has no effect.
	FeatureConvert Feature = "convert"

	// FeaturePdf is the /forms/pdf routes.
	FeaturePdf Feature = "pdf"

	// FeatureStages is the stages form field of the conversion routes.
	FeatureStages Feature = "stages"

	// FeatureWebhook is the webhook headers.
	FeatureWebhook Feature = "webhook"

	// FeatureDownloadFrom is the downloadFrom form field.
	FeatureDownloadFrom Feature = "download-from"
)

// features lists every [Feature], with the deprecated flag that turns it off
// too.
var features = []struct {
	name Feature
	flag string
}{
	{FeatureChromium, "chromium-disable-routes"},
	{FeatureLibreOffice, "libreoffice-disable-routes"},
	{FeatureConvert, ""},
	{FeaturePdf, "pdf-disable-routes"},
	{FeatureStages, "pdf-disable-stages"},
	{FeatureWebhook, "webhook-disable"},
	{FeatureDownloadFrom, "api-disable-download-from"},
}

// AddDisableFlag adds the flag that turns features off to fs. Every module
// reads it with [ParsedFlags.Disabled].
func AddDisableFlag(fs *flag.FlagSet) {
	fs.StringSlice(disableFlag, []string{}, "Turn features off: chromium, libreoffice, convert (the conversion without LibreOffice, which this version does not have), pdf (the /forms/pdf routes), stages (the stages field of the Chromium and LibreOffice routes), webhook, download-from - supports multiple values. An engine turned off never starts, and its routes answer 404")
}

// DeprecateDisableFlag deprecates the older flag of fs that turns feature off.
//
// It panics if fs has no such flag.
func DeprecateDisableFlag(fs *flag.FlagSet, feature Feature) {
	for _, f := range features {
		if f.name == feature {
			DeprecateFlag(fs, f.flag, fmt.Sprintf("%s with the value '%s'", FlagAndEnvVar(disableFlag), feature))
		}
	}
}

// Disabled reports whether the operator turned feature off, with --api-disable
// (API_DISABLE) or with the older flag of the feature. A flag the set does not
// hold turns nothing off.
func (f *ParsedFlags) Disabled(feature Feature) bool {
	if slices.Contains(f.disabledFeatures(), feature) {
		return true
	}

	for _, known := range features {
		if known.name == feature && known.flag != "" && f.Lookup(known.flag) != nil {
			return f.MustBool(known.flag)
		}
	}

	return false
}

// ValidateDisabled returns an error naming the flag, its environment variable
// and the valid values when the operator asked to turn off a feature that does
// not exist.
func (f *ParsedFlags) ValidateDisabled() error {
	names := make([]string, 0, len(features))
	for _, known := range features {
		names = append(names, string(known.name))
	}

	for _, feature := range f.disabledFeatures() {
		if !slices.Contains(names, string(feature)) {
			return fmt.Errorf("invalid value '%s' for %s: give one or more of %s", feature, FlagAndEnvVar(disableFlag), strings.Join(names, ", "))
		}
	}

	return nil
}

// LogDisabled tells the operator which of the features they turned off this
// version of Gotenberg does not have.
func (f *ParsedFlags) LogDisabled(ctx context.Context, logger *slog.Logger) {
	if slices.Contains(f.disabledFeatures(), FeatureConvert) {
		logger.InfoContext(ctx,
			fmt.Sprintf("%s: this version of Gotenberg has no '%s' to turn off; the value has no effect", FlagAndEnvVar(disableFlag), FeatureConvert),
			slog.String("flag", "--"+disableFlag),
			slog.String("env", EnvVarName(disableFlag)),
		)
	}
}

// disabledFeatures returns the values of the flag that turns features off,
// without the empty ones an empty environment variable leaves.
func (f *ParsedFlags) disabledFeatures() []Feature {
	if f.Lookup(disableFlag) == nil {
		return nil
	}

	var disabled []Feature
	for _, value := range f.MustStringSlice(disableFlag) {
		value = strings.TrimSpace(value)
		if value != "" {
			disabled = append(disabled, Feature(value))
		}
	}

	return disabled
}

package chromium

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"text/template/parse"
	"time"
	_ "time/tzdata" // The time zones ICU knows, and the system may not, such as US/Eastern.

	"github.com/dlclark/regexp2/v2"
	"github.com/gomarkdown/markdown"
	"github.com/labstack/echo/v5"
	"github.com/microcosm-cc/bluemonday"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/pdf"
)

// Bounds on the scoped extra HTTP headers feature. Chromium matches every
// scoped header against every paused sub-resource request, so the total
// matching work is the product of the header count and the sub-resource count.
// These caps bound the factors the client controls; [scopeMatchBudget] bounds
// the product. See https://github.com/gotenberg/gotenberg/issues/1588.
const (
	maxExtraHttpHeaders           = 64
	maxExtraHttpHeaderScopeLength = 1024

	// A scope pattern matches against a URL, which takes microseconds for any
	// reasonable pattern.
	extraHttpHeaderScopeMatchTimeout = 250 * time.Millisecond
)

// Bounds on the entries of a form field Chromium takes one by one. No real page
// meets them: browsers keep 180 cookies per domain, and a few thousand in all,
// and CSS defines about 40 media features.
const (
	maxCookies               = 3300
	maxEmulatedMediaFeatures = 64

	// maxInvalidCookies caps the invalid cookies a message names.
	maxInvalidCookies = 5
)

var sameSiteRegexp = regexp2.MustCompile(
	`("sameSite"\s*:\s*")(?i:(lax|strict|none))(")`,
	regexp2.None,
)

// renamedHint is the fix of a Gotenberg 8 field that Gotenberg 9 renamed.
func renamedHint(field string) string {
	return fmt.Sprintf("Gotenberg 9 renamed it '%s'", field)
}

// renamedFields maps the Gotenberg 8 Chromium fields every route took to the
// Gotenberg 9 name.
var renamedFields = map[string]string{
	"waitWindowStatus": renamedHint("waitForWindowStatus"),
}

// renamedPdfFields maps the Gotenberg 8 Chromium fields the PDF routes took to
// the Gotenberg 9 name.
var renamedPdfFields = map[string]string{
	"nativePageRanges":        renamedHint("nativePages"),
	"generateDocumentOutline": renamedHint("nativeBookmarks"),
	"generateTaggedPdf":       renamedHint("nativeTaggedPdf"),
}

// convertFormFieldHint returns the [api.FormData.RejectUnknown] hint of the
// Chromium PDF routes reading form: a renamed field, or the stage that
// replaced a post-processing field.
func convertFormFieldHint(form *api.FormData) func(field, value string, file bool) string {
	hint := pdf.FormFieldHintOf(form)

	return func(field, value string, file bool) string {
		if !file {
			if hint, ok := renamedFields[field]; ok {
				return hint
			}

			if hint, ok := renamedPdfFields[field]; ok {
				return hint
			}
		}

		return hint(field, value, file)
	}
}

// screenshotFormFieldHint is the [api.FormData.RejectUnknown] hint of the
// Chromium screenshot routes, which run no stage. Their file fields are
// free-form.
func screenshotFormFieldHint(field, _ string, file bool) string {
	if file {
		return ""
	}

	if field == pdf.StagesFormField {
		return "screenshots take no 'stages'"
	}

	return renamedFields[field]
}

// FormDataChromiumOptions creates [Options] from the form data.
//
// It falls back to the default value if the considered key is not present.
//
// JSON-encoded fields:
//   - failOnHttpStatusCodes: []int
//   - failOnResourceHttpStatusCodes: []int
//   - ignoreResourceHttpStatusDomains: []string
//   - ignoreResourceLoadingFailedDomains: []string
//   - failOnConsoleMessageTypes: []string
//   - cookies: []Cookie
//   - extraHttpHeaders: map[string]string
//   - emulatedMediaFeatures: map[string]string
//
// "ignoreResourceHttpStatusDomains" applies to the resource checks of
// "failOnResourceHttpStatusCodes", "ignoreResourceLoadingFailedDomains" to
// those of "failOnResourceLoadingFailed".
func FormDataChromiumOptions(ctx *api.Context) (*api.FormData, Options) {
	options := DefaultOptions()

	// The binding order is the order of the errors in a 400 response.
	form := ctx.FormData().
		Bool("skipNetworkIdleEvent", &options.SkipNetworkIdleEvent).
		Bool("skipNetworkAlmostIdleEvent", &options.SkipNetworkAlmostIdleEvent)
	api.JSON(form, "failOnHttpStatusCodes", &options.FailOnHttpStatusCodes, "a JSON array of status codes, such as [499,599]")
	api.JSON(form, "failOnResourceHttpStatusCodes", &options.FailOnResourceHttpStatusCodes, "a JSON array of status codes, such as [499,599]")
	api.JSON(form, "ignoreResourceHttpStatusDomains", &options.IgnoreResourceHttpStatusDomains, `a JSON array of domains, such as ["sentry.io"]`)

	form.Bool("failOnResourceLoadingFailed", &options.FailOnResourceLoadingFailed)
	api.JSON(form, "ignoreResourceLoadingFailedDomains", &options.IgnoreResourceLoadingFailedDomains, `a JSON array of domains, such as ["sentry.io"]`)

	form.
		Bool("failOnConsoleExceptions", &options.FailOnConsoleExceptions).
		Custom("failOnConsoleMessageTypes", func(value string) error {
			if value == "" {
				return nil
			}

			want := fmt.Errorf("want a JSON array of %s", api.OrList(consoleMessageTypes))

			var messageTypes []string
			err := json.Unmarshal([]byte(value), &messageTypes)
			if err != nil {
				return want
			}

			for _, messageType := range messageTypes {
				if !slices.Contains(consoleMessageTypes, messageType) {
					return want
				}
			}

			options.FailOnConsoleMessageTypes = messageTypes
			return nil
		}).
		Bool("failOnMissingFonts", &options.FailOnMissingFonts).
		Custom("waitDelay", func(value string) error {
			if value == "" {
				return nil
			}

			delay, err := time.ParseDuration(value)
			if err != nil {
				return errors.New("want a duration such as 500ms or 2s")
			}

			// The wait cannot end before the request times out: refuse it
			// now rather than hold the connection for the whole limit.
			if timeout := ctx.Timeout(); timeout > 0 && delay >= timeout {
				return fmt.Errorf("must be shorter than the API timeout of %s: raise --api-timeout (API_TIMEOUT) or lower the delay", timeout)
			}

			options.WaitDelay = delay
			return nil
		}).
		String("waitForWindowStatus", &options.WaitForWindowStatus).
		String("waitForExpression", &options.WaitForExpression).
		String("waitForSelector", &options.WaitForSelector).
		Custom("cookies", func(value string) error {
			if value == "" {
				return nil
			}

			var cookies []Cookie

			// sameSite attribute from cookies must accept case-insensitive
			// values.
			// See https://github.com/gotenberg/gotenberg/issues/1331.
			normalized, err := sameSiteRegexp.ReplaceFunc(value, func(m regexp2.Match) string {
				groups := m.Groups()
				provided := groups[2].String()
				var canon string
				switch strings.ToLower(provided) {
				case "lax":
					canon = "Lax"
				case "strict":
					canon = "Strict"
				case "none":
					canon = "None"
				default:
					canon = provided
				}
				return groups[1].String() + canon + groups[3].String()
			}, -1, -1)
			if err != nil {
				return fmt.Errorf("normalize sameSite from cookies: %w", err)
			}

			// The decoder's reason, such as the character it stopped at, is
			// the most precise hint for a JSON array of cookies.
			err = json.Unmarshal([]byte(normalized), &cookies)
			if err != nil {
				return err
			}

			if len(cookies) > maxCookies {
				return fmt.Errorf("too many cookies, expected at most %d", maxCookies)
			}

			var invalid []error
			for i, cookie := range cookies {
				if strings.TrimSpace(cookie.Name) == "" || strings.TrimSpace(cookie.Value) == "" || strings.TrimSpace(cookie.Domain) == "" {
					invalid = append(invalid, fmt.Errorf("cookie %d must have its name, value and domain set", i))
				}
			}
			if more := len(invalid) - maxInvalidCookies; more > 0 {
				invalid = append(invalid[:maxInvalidCookies], fmt.Errorf("and %d more invalid cookies", more))
			}

			options.Cookies = cookies
			return errors.Join(invalid...)
		}).
		String("userAgent", &options.UserAgent).
		Custom("extraHttpHeaders", func(value string) error {
			if value == "" {
				return nil
			}

			var extraHttpHeaders []ExtraHttpHeader

			// The decoder's reason, such as the character it stopped at, is
			// the most precise hint for a JSON object of headers.
			var headers map[string]string
			err := json.Unmarshal([]byte(value), &headers)
			if err != nil {
				return err
			}

			if len(headers) > maxExtraHttpHeaders {
				return fmt.Errorf("too many headers, got %d, expected at most %d", len(headers), maxExtraHttpHeaders)
			}

			for k, v := range headers {
				var scope string
				var valueTokens []string
				var invalidScopeToken bool

				tokens := strings.SplitSeq(v, ";")
				for token := range tokens {
					// Only the exact key "scope" is special: a value such as
					// "scoped" is a plain token.
					key, _, _ := strings.Cut(token, "=")
					if strings.EqualFold(strings.TrimSpace(key), "scope") {
						tokenNoSpaces := strings.Join(strings.Fields(token), "")
						parts := strings.SplitN(tokenNoSpaces, "=", 2)

						if len(parts) == 2 && parts[1] != "" {
							scope = parts[1]
						} else {
							err = errors.Join(err, fmt.Errorf("invalid scope '%s' for header '%s'", scope, k))
							invalidScopeToken = true
							break
						}
					} else if token != "" {
						valueTokens = append(valueTokens, token)
					}
				}

				if invalidScopeToken {
					continue
				}

				var scopeRegexp *regexp2.Regexp
				if len(scope) > 0 {
					if len(scope) > maxExtraHttpHeaderScopeLength {
						err = errors.Join(err, fmt.Errorf("scope regex pattern for header '%s' is too long, got %d characters, expected at most %d", k, len(scope), maxExtraHttpHeaderScopeLength))
						continue
					}

					p, errCompile := regexp2.Compile(scope, regexp2.None)
					if errCompile != nil {
						err = errors.Join(err, fmt.Errorf("invalid scope regex pattern for header '%s': %w", k, errCompile))
						continue
					}
					p.MatchTimeout = extraHttpHeaderScopeMatchTimeout
					scopeRegexp = p
				}

				extraHttpHeaders = append(extraHttpHeaders, ExtraHttpHeader{
					Name:  k,
					Value: strings.Join(valueTokens, "; "),
					Scope: scopeRegexp,
				})
			}

			// JSON objects are unordered, and so is a map: sort for a stable
			// order across requests.
			slices.SortFunc(extraHttpHeaders, func(a, b ExtraHttpHeader) int {
				return strings.Compare(a.Name, b.Name)
			})

			options.ExtraHttpHeaders = extraHttpHeaders
			return err
		}).
		Custom("emulatedMediaType", func(value string) error {
			if value == "" {
				return nil
			}

			if value != "screen" && value != "print" {
				return errors.New("want screen or print")
			}

			options.EmulatedMediaType = value

			return nil
		}).
		Custom("emulatedMediaFeatures", func(value string) error {
			if value == "" {
				return nil
			}

			var emulatedMediaFeatures []EmulatedMediaFeature

			var features map[string]string
			err := json.Unmarshal([]byte(value), &features)
			if err != nil {
				return errors.New(`want a JSON object of media features, such as {"prefers-color-scheme":"dark"}`)
			}

			if len(features) > maxEmulatedMediaFeatures {
				return fmt.Errorf("too many media features, got %d, expected at most %d", len(features), maxEmulatedMediaFeatures)
			}

			for k, v := range features {
				emulatedMediaFeatures = append(emulatedMediaFeatures, EmulatedMediaFeature{
					Name:  k,
					Value: v,
				})
			}

			// JSON objects are unordered, and so is a map: sort for a stable
			// order across requests.
			slices.SortFunc(emulatedMediaFeatures, func(a, b EmulatedMediaFeature) int {
				return strings.Compare(a.Name, b.Name)
			})

			options.EmulatedMediaFeatures = emulatedMediaFeatures
			return err
		}).
		Custom("timezone", func(value string) error {
			return parseTimezone(value, &options.Timezone)
		}).
		Custom("locale", func(value string) error {
			return parseLocale(value, &options.Locale)
		}).
		Bool("omitBackground", &options.OmitBackground)

	return form, options
}

// parseTimezone sets target to value, an IANA time zone name.
func parseTimezone(value string, target *string) error {
	if value == "" {
		return nil
	}

	// Local is the name Go gives to the time zone of the server.
	_, err := time.LoadLocation(value)
	if err != nil || value == "Local" {
		return errors.New("want an IANA time zone name, such as Europe/Paris or UTC")
	}

	*target = value

	return nil
}

// localePattern matches the BCP 47 language tags of a locale: a language, an
// optional script and an optional region, such as fr, en-AU, es-419 or
// zh-Hans-CN. The LibreOffice route takes the same.
var localePattern = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z]{4})?(-(?:[A-Za-z]{2}|[0-9]{3}))?$`)

// parseLocale sets target to value, a BCP 47 language tag.
func parseLocale(value string, target *string) error {
	if value == "" {
		return nil
	}

	if !localePattern.MatchString(value) {
		return errors.New("want a BCP 47 language tag, such as en-AU or de-DE")
	}

	*target = value

	return nil
}

// maxPdfDeviceScaleFactor is the largest device scale factor of the PDF routes.
// Chromium draws the page in memory at that scale before it prints.
const maxPdfDeviceScaleFactor = 10

// checkDeviceScaleFactor returns the check of a device scale factor up to
// limit.
func checkDeviceScaleFactor(limit float64) func(float64) error {
	return func(value float64) error {
		if value < 0 || value > limit {
			if math.IsInf(limit, 1) {
				return errors.New("want 0 or more")
			}

			return fmt.Errorf("want a number from 0 to %g", limit)
		}

		return nil
	}
}

// FormDataChromiumPdfOptions creates [PdfOptions] from the form data. Fallback to
// the default value if the considered key is not present.
func FormDataChromiumPdfOptions(ctx *api.Context) (*api.FormData, PdfOptions) {
	form, options := FormDataChromiumOptions(ctx)
	pdfOptions := DefaultPdfOptions()
	pdfOptions.Options = options

	// A paper size sets the width and height, which paperWidth and paperHeight
	// then override one at a time.
	form.PaperSize("paperSize", &pdfOptions.PaperWidth, &pdfOptions.PaperHeight)

	form.
		Bool("landscape", &pdfOptions.Landscape).
		Bool("printBackground", &pdfOptions.PrintBackground).
		Float64("scale", &pdfOptions.Scale).
		Custom("scale", func(value string) error {
			return checkScale(value, pdfOptions.Scale)
		}).
		Bool("singlePage", &pdfOptions.SinglePage).
		Inches("paperWidth", &pdfOptions.PaperWidth).
		Custom("paperWidth", func(value string) error {
			return checkLength(value, pdfOptions.PaperWidth)
		}).
		Inches("paperHeight", &pdfOptions.PaperHeight).
		Custom("paperHeight", func(value string) error {
			return checkLength(value, pdfOptions.PaperHeight)
		}).
		Inches("marginTop", &pdfOptions.MarginTop).
		Custom("marginTop", func(value string) error {
			return checkLength(value, pdfOptions.MarginTop)
		}).
		Inches("marginBottom", &pdfOptions.MarginBottom).
		Custom("marginBottom", func(value string) error {
			return checkLength(value, pdfOptions.MarginBottom)
		}).
		Inches("marginLeft", &pdfOptions.MarginLeft).
		Custom("marginLeft", func(value string) error {
			return checkLength(value, pdfOptions.MarginLeft)
		}).
		Inches("marginRight", &pdfOptions.MarginRight).
		Custom("marginRight", func(value string) error {
			return checkLength(value, pdfOptions.MarginRight)
		}).
		String("nativePages", &pdfOptions.PageRanges).
		Content("header.html", &pdfOptions.HeaderTemplate).
		Content("footer.html", &pdfOptions.FooterTemplate).
		Bool("preferCssPageSize", &pdfOptions.PreferCssPageSize).
		Bool("nativeBookmarks", &pdfOptions.GenerateDocumentOutline).
		Bool("nativeTaggedPdf", &pdfOptions.GenerateTaggedPdf).
		Float64("deviceScaleFactor", &pdfOptions.DeviceScaleFactor, checkDeviceScaleFactor(maxPdfDeviceScaleFactor))

	return form, pdfOptions
}

// Chromium's documented range for the print scale.
const (
	minScale = 0.1
	maxScale = 2.0
)

// checkScale rejects a scale outside Chromium's range, which Chromium only
// reports as a generic printer settings error. An empty value, or one the
// binding rejected, leaves the default scale and passes.
func checkScale(value string, scale float64) error {
	if value == "" || (scale >= minScale && scale <= maxScale) {
		return nil
	}

	return fmt.Errorf("want a number from %g to %g", minScale, maxScale)
}

// checkLength rejects a negative paper dimension or margin, which Chromium
// only reports as a generic printer settings error. inches is the value the
// binding parsed, or the default when it rejected the field.
func checkLength(value string, inches float64) error {
	if value == "" || inches >= 0 {
		return nil
	}

	return errors.New("want a length of 0 or more")
}

// maxDeviceSide is the longest side Chromium takes in
// Emulation.setDeviceMetricsOverride. A side of 0 keeps the window's own.
const maxDeviceSide = 10_000_000

// FormDataChromiumScreenshotOptions creates [ScreenshotOptions] from the form
// data. Fallback to the default value if the considered key is not present.
func FormDataChromiumScreenshotOptions(ctx *api.Context) (*api.FormData, ScreenshotOptions) {
	form, options := FormDataChromiumOptions(ctx)
	screenshotOptions := DefaultScreenshotOptions()
	screenshotOptions.Options = options

	form.
		Int("width", &screenshotOptions.Width, api.Min(0), api.Max(maxDeviceSide)).
		Int("height", &screenshotOptions.Height, api.Min(0), api.Max(maxDeviceSide)).
		Bool("clip", &screenshotOptions.Clip).
		String("selector", &screenshotOptions.Selector).
		Custom("format", func(value string) error {
			if value == "" {
				return nil
			}

			if value != "png" && value != "jpeg" && value != "webp" {
				return errors.New("want png, jpeg or webp")
			}

			screenshotOptions.Format = value

			return nil
		}).
		Int("quality", &screenshotOptions.Quality, api.Min(1), api.Max(100)).
		Bool("optimizeForSpeed", &screenshotOptions.OptimizeForSpeed).
		Float64("deviceScaleFactor", &screenshotOptions.DeviceScaleFactor, checkDeviceScaleFactor(math.Inf(1)))

	return form, screenshotOptions
}

// validateUrlScheme returns an HTTP 400 [api] error unless rawURL uses the
// http:// or https:// scheme. /forms/chromium/convert/url and
// /forms/chromium/screenshot/url accept user-supplied URLs and are intended
// for navigating to remote HTTP(S) resources.
//
// file:// lets a caller reach Chromium's working directory through the
// default deny-list's /tmp/ allowance, which exists only to serve main-page
// HTML/Markdown that the other routes generate. Chromium's own schemes are
// worse: devtools:// pages expose privileged bindings such as
// InspectorFrontendHost, so evaluating waitForExpression there reads local
// files, and chrome:// pages can crash or restart the browser. Filter the
// scheme at the route layer, where no request-scoped allowedFilePrefixes
// exists and before Chromium navigates.
func validateUrlScheme(rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		// The client's message names its URL whole; the logged error, through
		// [gotenberg.RedactURLError], does not.
		message := fmt.Sprintf("Invalid URL: %s", err)

		return api.WrapError(
			fmt.Errorf("parse URL: %w", gotenberg.RedactURLError(err)),
			api.NewSentinelHttpError(http.StatusBadRequest, message),
		)
	}

	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
		return nil
	case "file":
		return api.WrapError(
			errors.New("file:// scheme not allowed on URL route"),
			api.NewSentinelHttpError(
				http.StatusBadRequest,
				"file:// URLs are not accepted on this route. Use the /convert/html or /convert/markdown routes to render local HTML",
			),
		)
	default:
		return api.WrapError(
			fmt.Errorf("%q scheme not allowed on URL route", parsed.Scheme),
			api.NewSentinelHttpError(
				http.StatusBadRequest,
				"Invalid form data: form field 'url' must be an http:// or https:// URL",
			),
		)
	}
}

// convertUrlRoute returns an [api.Route] which can convert a URL to PDF.
func convertUrlRoute(chromium Api, processor *pdf.Processor) api.Route {
	return api.Route{
		Method:      http.MethodPost,
		Path:        "/forms/chromium/convert/url",
		IsMultipart: true,
		Handler: func(c *echo.Context) error {
			ctx := c.Get("context").(*api.Context)
			form, options := FormDataChromiumPdfOptions(ctx)
			stages, files, err := processor.FormDataStages(form)
			if err != nil {
				return err
			}

			var url string
			err = form.
				MandatoryString("url", &url).
				RejectUnknown(convertFormFieldHint(form)).
				Validate()
			if err != nil {
				return fmt.Errorf("validate form data: %w", err)
			}

			err = validateUrlScheme(url)
			if err != nil {
				return fmt.Errorf("reject URL scheme: %w", err)
			}

			err = convertUrl(ctx, chromium, processor, url, options, stages, files)
			if err != nil {
				return fmt.Errorf("convert URL to PDF: %w", err)
			}

			return nil
		},
	}
}

// screenshotUrlRoute returns an [api.Route] which can take a screenshot from a
// URL.
func screenshotUrlRoute(chromium Api) api.Route {
	return api.Route{
		Method:      http.MethodPost,
		Path:        "/forms/chromium/screenshot/url",
		IsMultipart: true,
		Handler: func(c *echo.Context) error {
			ctx := c.Get("context").(*api.Context)
			form, options := FormDataChromiumScreenshotOptions(ctx)

			var url string
			err := form.
				MandatoryString("url", &url).
				RejectUnknown(screenshotFormFieldHint).
				Validate()
			if err != nil {
				return fmt.Errorf("validate form data: %w", err)
			}

			err = validateUrlScheme(url)
			if err != nil {
				return fmt.Errorf("reject URL scheme: %w", err)
			}

			err = screenshotUrl(ctx, chromium, url, options)
			if err != nil {
				return fmt.Errorf("URL screenshot: %w", err)
			}

			return nil
		},
	}
}

// convertHtmlRoute returns an [api.Route] which can convert an HTML file to
// PDF.
func convertHtmlRoute(chromium Api, processor *pdf.Processor) api.Route {
	return api.Route{
		Method:      http.MethodPost,
		Path:        "/forms/chromium/convert/html",
		IsMultipart: true,
		Handler: func(c *echo.Context) error {
			ctx := c.Get("context").(*api.Context)
			form, options := FormDataChromiumPdfOptions(ctx)
			stages, files, err := processor.FormDataStages(form)
			if err != nil {
				return err
			}

			var inputPath string
			err = form.
				MandatoryPath("index.html", &inputPath).
				RejectUnknown(convertFormFieldHint(form)).
				Validate()
			if err != nil {
				return fmt.Errorf("validate form data: %w", err)
			}

			url := fmt.Sprintf("file://%s", inputPath)
			options.AllowedFilePrefixes = []string{ctx.DirPath()}
			options.LocalPage = url
			err = convertUrl(ctx, chromium, processor, url, options, stages, files)
			if err != nil {
				return fmt.Errorf("convert HTML to PDF: %w", err)
			}

			return nil
		},
	}
}

// screenshotHtmlRoute returns an [api.Route] which can take a screenshot from
// an HTML file.
func screenshotHtmlRoute(chromium Api) api.Route {
	return api.Route{
		Method:      http.MethodPost,
		Path:        "/forms/chromium/screenshot/html",
		IsMultipart: true,
		Handler: func(c *echo.Context) error {
			ctx := c.Get("context").(*api.Context)
			form, options := FormDataChromiumScreenshotOptions(ctx)

			var inputPath string
			err := form.
				MandatoryPath("index.html", &inputPath).
				RejectUnknown(screenshotFormFieldHint).
				Validate()
			if err != nil {
				return fmt.Errorf("validate form data: %w", err)
			}

			url := fmt.Sprintf("file://%s", inputPath)
			options.AllowedFilePrefixes = []string{ctx.DirPath()}
			options.LocalPage = url
			err = screenshotUrl(ctx, chromium, url, options)
			if err != nil {
				return fmt.Errorf("HTML screenshot: %w", err)
			}

			return nil
		},
	}
}

// convertMarkdownRoute returns an [api.Route] which can convert markdown files
// to PDF.
func convertMarkdownRoute(chromium Api, processor *pdf.Processor) api.Route {
	return api.Route{
		Method:      http.MethodPost,
		Path:        "/forms/chromium/convert/markdown",
		IsMultipart: true,
		Handler: func(c *echo.Context) error {
			ctx := c.Get("context").(*api.Context)
			form, options := FormDataChromiumPdfOptions(ctx)
			stages, files, err := processor.FormDataStages(form)
			if err != nil {
				return err
			}

			var (
				inputPath     string
				markdownPaths []string
			)

			err = form.
				MandatoryPath("index.html", &inputPath).
				MandatoryPaths([]string{".md"}, &markdownPaths).
				RejectUnknown(convertFormFieldHint(form)).
				Validate()
			if err != nil {
				return fmt.Errorf("validate form data: %w", err)
			}

			url, err := markdownToHtml(ctx, inputPath, markdownPaths)
			if err != nil {
				return fmt.Errorf("transform markdown file(s) to HTML: %w", err)
			}

			options.AllowedFilePrefixes = []string{ctx.DirPath()}
			options.LocalPage = url
			err = convertUrl(ctx, chromium, processor, url, options, stages, files)
			if err != nil {
				return fmt.Errorf("convert markdown to PDF: %w", err)
			}

			return nil
		},
	}
}

// screenshotMarkdownRoute returns an [api.Route] which can take a screenshot
// from Markdown files.
func screenshotMarkdownRoute(chromium Api) api.Route {
	return api.Route{
		Method:      http.MethodPost,
		Path:        "/forms/chromium/screenshot/markdown",
		IsMultipart: true,
		Handler: func(c *echo.Context) error {
			ctx := c.Get("context").(*api.Context)
			form, options := FormDataChromiumScreenshotOptions(ctx)

			var (
				inputPath     string
				markdownPaths []string
			)

			err := form.
				MandatoryPath("index.html", &inputPath).
				MandatoryPaths([]string{".md"}, &markdownPaths).
				RejectUnknown(screenshotFormFieldHint).
				Validate()
			if err != nil {
				return fmt.Errorf("validate form data: %w", err)
			}

			url, err := markdownToHtml(ctx, inputPath, markdownPaths)
			if err != nil {
				return fmt.Errorf("transform markdown file(s) to HTML: %w", err)
			}

			options.AllowedFilePrefixes = []string{ctx.DirPath()}
			options.LocalPage = url
			err = screenshotUrl(ctx, chromium, url, options)
			if err != nil {
				return fmt.Errorf("markdown screenshot: %w", err)
			}

			return nil
		},
	}
}

// markdownPageWant says what the index.html of a Markdown route may hold.
const markdownPageWant = `want text and {{ toHTML "<file>" }} actions`

// markdownPagePart is a piece of the index.html of a Markdown route: either
// text written as is, or a Markdown file rendered to HTML in its place.
type markdownPagePart struct {
	text         string
	markdownPath string
}

// markdownToHtml writes the index.html at inputPath to a new HTML file in the
// request's working directory, with each {{ toHTML "<file>" }} action replaced
// by the sanitized HTML of that Markdown file, and returns the file:// URL of
// the result.
//
// The page is parsed, never executed: it holds text, comments and toHTML
// actions naming one of markdownPaths with a string literal, each file at most
// once. The result is the page's text and each Markdown file rendered once, so
// its size follows the upload's.
func markdownToHtml(ctx *api.Context, inputPath string, markdownPaths []string) (string, error) {
	parts, err := parseMarkdownPage(ctx, inputPath, markdownPaths)
	if err != nil {
		return "", err
	}

	outputPath := ctx.GeneratePath(".html")

	err = writeMarkdownPage(ctx, outputPath, parts)
	if err != nil {
		return "", fmt.Errorf("write HTML file: %w", err)
	}

	return fmt.Sprintf("file://%s", outputPath), nil
}

// parseMarkdownPage splits the index.html at inputPath into the parts
// [writeMarkdownPage] writes. It answers 400 for a page holding anything but
// text, comments and {{ toHTML "<file>" }} actions, for a Markdown file named
// twice, and for Markdown files the request lacks.
func parseMarkdownPage(ctx *api.Context, inputPath string, markdownPaths []string) ([]markdownPagePart, error) {
	name := ctx.OriginalFilename(inputPath)

	b, err := os.ReadFile(inputPath)
	if err != nil {
		return nil, fmt.Errorf("read '%s': %w", name, err)
	}

	// Without the builtins, an action calling any function but toHTML fails
	// to parse.
	tree := parse.New(name)
	trees := make(map[string]*parse.Tree)

	_, err = tree.Parse(string(b), "{{", "}}", trees, map[string]any{"toHTML": true})
	if err != nil {
		return nil, invalidMarkdownPage(name, err, strings.TrimPrefix(err.Error(), "template: "))
	}

	// A define or block action adds a tree, or replaces the page's own when it
	// takes its name.
	if len(trees) != 1 || trees[name] != tree || tree.Root == nil {
		return nil, invalidMarkdownPage(name, errors.New("page defines templates"), "got a define or block action")
	}

	byFilename := make(map[string]string, len(markdownPaths))
	for _, markdownPath := range markdownPaths {
		byFilename[ctx.OriginalFilename(markdownPath)] = markdownPath
	}

	var (
		parts    []markdownPagePart
		seen     = make(map[string]bool)
		notFound reports
	)

	for _, node := range tree.Root.Nodes {
		switch node := node.(type) {
		case *parse.TextNode:
			parts = append(parts, markdownPagePart{text: string(node.Text)})
		case *parse.CommentNode:
		case *parse.ActionNode:
			filename, ok := toHTMLArgument(node)
			if !ok {
				return nil, unsupportedMarkdownPageNode(name, tree, node)
			}

			if seen[filename] {
				location, _ := tree.ErrorContext(node)
				return nil, api.WrapError(
					fmt.Errorf("markdown file '%s' named twice at %s", filename, location),
					api.NewSentinelHttpError(
						http.StatusBadRequest,
						fmt.Sprintf("Invalid form data: file '%s' is invalid (%s: got toHTML on '%s' a second time, want one toHTML action per Markdown file)", name, location, filename),
					),
				)
			}
			seen[filename] = true

			markdownPath, ok := byFilename[filename]
			if !ok {
				notFound.add(fmt.Sprintf("'%s'", filename))
				continue
			}

			parts = append(parts, markdownPagePart{markdownPath: markdownPath})
		default:
			return nil, unsupportedMarkdownPageNode(name, tree, node)
		}
	}

	if !notFound.empty() {
		names := notFound.text("file")
		return nil, api.WrapError(
			fmt.Errorf("markdown files not found: %s", names),
			api.NewSentinelHttpError(
				http.StatusBadRequest,
				fmt.Sprintf("Markdown file(s) not found: %s", names),
			),
		)
	}

	return parts, nil
}

// toHTMLArgument returns the filename of an action that is exactly
// {{ toHTML "<file>" }}: one command, no variable, the toHTML function and one
// string literal.
func toHTMLArgument(node *parse.ActionNode) (string, bool) {
	pipe := node.Pipe
	if pipe == nil || pipe.IsAssign || len(pipe.Decl) != 0 || len(pipe.Cmds) != 1 {
		return "", false
	}

	args := pipe.Cmds[0].Args
	if len(args) != 2 {
		return "", false
	}

	identifier, ok := args[0].(*parse.IdentifierNode)
	if !ok || identifier.Ident != "toHTML" {
		return "", false
	}

	filename, ok := args[1].(*parse.StringNode)
	if !ok {
		return "", false
	}

	return filename.Text, true
}

// unsupportedMarkdownPageNode answers 400 for a node of an index.html other
// than text, a comment or a {{ toHTML "<file>" }} action. The message quotes
// the node's opening action only, as the node may span the page.
func unsupportedMarkdownPageNode(name string, tree *parse.Tree, node parse.Node) error {
	location, context := tree.ErrorContext(node)

	before, _, found := strings.Cut(context, "}}")
	if found {
		context = before + "}}"
	}

	return invalidMarkdownPage(
		name,
		fmt.Errorf("unsupported node at %s", location),
		fmt.Sprintf("%s: got '%s'", location, context),
	)
}

// invalidMarkdownPage answers 400 for an index.html holding more than text
// and {{ toHTML "<file>" }} actions.
func invalidMarkdownPage(name string, err error, detail string) error {
	return api.WrapError(
		fmt.Errorf("parse '%s': %w", name, err),
		api.NewSentinelHttpError(
			http.StatusBadRequest,
			fmt.Sprintf("Invalid form data: file '%s' is invalid (%s, %s)", name, detail, markdownPageWant),
		),
	)
}

// writeMarkdownPage writes parts to a new file at path, rendering each
// Markdown file with the user-generated content policy of bluemonday. It
// stops between parts once ctx is done.
func writeMarkdownPage(ctx *api.Context, path string, parts []markdownPagePart) (err error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create file: %w", err)
	}
	defer func() {
		errClose := f.Close()
		if err == nil && errClose != nil {
			err = fmt.Errorf("close file: %w", errClose)
		}
	}()

	w := bufio.NewWriter(f)
	policy := bluemonday.UGCPolicy()

	for _, part := range parts {
		err = ctx.Err()
		if err != nil {
			return fmt.Errorf("context: %w", err)
		}

		if part.markdownPath == "" {
			_, err = w.WriteString(part.text)
			if err != nil {
				return fmt.Errorf("write text: %w", err)
			}

			continue
		}

		var b []byte
		b, err = os.ReadFile(part.markdownPath)
		if err != nil {
			return fmt.Errorf("read markdown file '%s': %w", ctx.OriginalFilename(part.markdownPath), err)
		}

		unsafe := markdown.ToHTML(b, nil, nil)

		_, err = w.Write(policy.SanitizeBytes(unsafe))
		if err != nil {
			return fmt.Errorf("write markdown file '%s': %w", ctx.OriginalFilename(part.markdownPath), err)
		}
	}

	err = w.Flush()
	if err != nil {
		return fmt.Errorf("flush: %w", err)
	}

	return nil
}

// convertUrl prints url to PDF with Chromium and runs stages on the result.
//
// When the stages extract the text as Markdown, Chromium prints a tagged PDF
// whatever nativeTaggedPdf says: Markdown reads its headings, lists and tables
// from the structure tree, and an untagged print gives it only the layout,
// where Chromium sets each styled run of text apart and draws list bullets as
// shapes.
func convertUrl(ctx *api.Context, chromium Api, processor *pdf.Processor, url string, options PdfOptions, stages pdf.Stages, files map[string]string) error {
	if stages.ExtractsMarkdown() && !options.GenerateTaggedPdf {
		ctx.Log().DebugContext(ctx, "Markdown extraction requested, enabling tagged PDF because Markdown reads the structure tree")
		options.GenerateTaggedPdf = true
	}

	outputPath := ctx.GeneratePath(".pdf")
	// See https://github.com/gotenberg/gotenberg/issues/1130.
	filename := ctx.OutputFilename(outputPath)
	outputPath = ctx.GeneratePathFromFilename(filename)

	err := chromium.Pdf(ctx, ctx.Log(), url, outputPath, options)
	err = handleChromiumError(err, options.Options, ctx.Timeout())
	if err != nil {
		if errors.Is(err, ErrOmitBackgroundWithoutPrintBackground) {
			return api.WrapError(
				fmt.Errorf("convert to PDF: %w", err),
				api.NewSentinelHttpError(
					http.StatusBadRequest,
					"omitBackground requires printBackground set to true",
				),
			)
		}

		if errors.Is(err, ErrPrintingFailed) {
			return api.WrapError(
				fmt.Errorf("convert to PDF: %w", err),
				api.NewSentinelHttpError(
					http.StatusBadRequest,
					"Chromium failed to print the PDF; this usually happens when the page is too large",
				),
			)
		}

		if errors.Is(err, ErrInvalidPrinterSettings) {
			return api.WrapError(
				fmt.Errorf("convert to PDF: %w", err),
				api.NewSentinelHttpError(
					http.StatusBadRequest,
					"Chromium does not handle the provided settings; please check for aberrant form values",
				),
			)
		}

		if errors.Is(err, ErrPageRangesExceedsPageCount) {
			return api.WrapError(
				fmt.Errorf("convert to PDF: %w", err),
				api.NewSentinelHttpError(
					http.StatusBadRequest,
					fmt.Sprintf("The pages '%s' of the form field 'nativePages' exceed the page count", options.PageRanges),
				),
			)
		}

		if errors.Is(err, ErrPageRangesSyntaxError) {
			return api.WrapError(
				fmt.Errorf("convert to PDF: %w", err),
				api.NewSentinelHttpError(
					http.StatusBadRequest,
					fmt.Sprintf("Chromium cannot read the pages '%s' of the form field 'nativePages'; valid values look like '1-4', '2' or '1,3,5-7'", options.PageRanges),
				),
			)
		}

		return fmt.Errorf("convert to PDF: %w", err)
	}

	outputPaths, err := processor.Run(ctx, stages, []string{outputPath}, files)
	if err != nil {
		return fmt.Errorf("run stages: %w", err)
	}

	err = ctx.AddOutputPaths(outputPaths...)
	if err != nil {
		return fmt.Errorf("add output paths: %w", err)
	}

	return nil
}

func screenshotUrl(ctx *api.Context, chromium Api, url string, options ScreenshotOptions) error {
	ext := fmt.Sprintf(".%s", options.Format)
	outputPath := ctx.GeneratePath(ext)

	err := chromium.Screenshot(ctx, ctx.Log(), url, outputPath, options)
	if errors.Is(err, ErrScreenshotSelectorNotFound) {
		err = api.WrapError(
			err,
			api.NewSentinelHttpError(
				http.StatusBadRequest,
				fmt.Sprintf("The selector '%s' (selector) matched no element with a visible box", options.Selector),
			),
		)
	} else {
		err = handleChromiumError(err, options.Options, ctx.Timeout())
	}
	if err != nil {
		return fmt.Errorf("screenshot: %w", err)
	}

	err = ctx.AddOutputPaths(outputPath)
	if err != nil {
		return fmt.Errorf("add output path: %w", err)
	}

	return nil
}

// ipv4Part matches the last label of a host the WHATWG URL Standard parses
// as an IPv4 address: digits, or a 0x-prefixed hexadecimal number.
var ipv4Part = regexp.MustCompile(`^(?:[0-9]+|0[xX][0-9a-fA-F]*)$`)

// endsInANumber reports whether Chromium reads host as an IPv4 address, in
// any of the forms the WHATWG URL Standard accepts, such as 2130706433 or
// 0x7f.1 (see its "ends in a number checker").
func endsInANumber(host string) bool {
	labels := strings.Split(host, ".")
	if len(labels) > 1 && labels[len(labels)-1] == "" {
		labels = labels[:len(labels)-1]
	}

	return ipv4Part.MatchString(labels[len(labels)-1])
}

// handleChromiumError words the answer to a conversion that failed on
// something the client or the operator can fix. limit is the time limit of the
// request.
func handleChromiumError(err error, options Options, limit time.Duration) error {
	if err == nil {
		return nil
	}

	// Gotenberg cannot tell which page held the memory: every conversion in
	// flight fails, and each may succeed once retried on its own.
	if errors.Is(err, ErrChromiumMemoryLimitExceeded) {
		found := ""

		var memoryErr *memoryLimitError
		if errors.As(err, &memoryErr) {
			found = fmt.Sprintf(" (it held %s, over the %s allowed)", memoryErr.limit.Format(int64(memoryErr.held)), memoryErr.limit) //nolint:gosec // a memory fits an int64.
		}

		return api.WrapError(
			err,
			api.NewSentinelHttpError(
				http.StatusServiceUnavailable,
				fmt.Sprintf("Chromium exceeded its memory limit while processing the request%s, and Gotenberg restarted it. Retry; if the request alone exceeds it, reduce the page, or raise --chromium-max-memory (env CHROMIUM_MAX_MEMORY) on the server.", found),
			),
		)
	}

	if errors.Is(err, errContainerOutOfMemory) {
		return api.WrapError(
			err,
			api.NewSentinelHttpError(
				http.StatusServiceUnavailable,
				"The server ran out of memory while Chromium processed the request. Retry; if the problem persists, reduce the page, give the server more memory, or lower --chromium-max-concurrency (env CHROMIUM_MAX_CONCURRENCY).",
			),
		)
	}

	if errors.Is(err, ErrChromiumCrashed) {
		return api.WrapError(
			err,
			api.NewSentinelHttpError(
				http.StatusServiceUnavailable,
				"Chromium crashed while processing the request. Retry, or reduce the workload if the problem persists.",
			),
		)
	}

	// A URL whose host does not resolve reveals nothing of the filters: name
	// the host, rather than the generic 403 of a policy refusal. The answer
	// wraps the resolver's error alone, so that its 400 is not read as a
	// filtered URL's. Only the URL routes navigate to a host. A host Chromium
	// reads as an IPv4 address, such as 2130706433 for 127.0.0.1, is no DNS
	// failure but a way around the IP checks: it keeps the generic 403.
	var unresolvable *gotenberg.UnresolvableHostError
	if errors.As(err, &unresolvable) && !endsInANumber(unresolvable.Host) {
		return api.WrapError(
			fmt.Errorf("resolve host %q: %w", unresolvable.Host, unresolvable.Err),
			api.NewSentinelHttpError(http.StatusBadRequest, fmt.Sprintf("Invalid form data: form field 'url' is invalid: the host '%s' does not resolve", unresolvable.Host)),
		)
	}

	var cookieRefused *cookieRefusedError
	if errors.As(err, &cookieRefused) {
		return api.WrapError(
			err,
			api.NewSentinelHttpError(http.StatusBadRequest, cookieRefused.message()),
		)
	}

	var fieldRefused *fieldRefusedError
	if errors.As(err, &fieldRefused) {
		return api.WrapError(
			err,
			api.NewSentinelHttpError(http.StatusBadRequest, fieldRefused.message()),
		)
	}

	var missingFonts *missingFontsError
	if errors.As(err, &missingFonts) {
		return api.WrapError(
			err,
			api.NewSentinelHttpError(http.StatusConflict, missingFonts.message()),
		)
	}

	var headerRefused *headerRefusedError
	if errors.As(err, &headerRefused) {
		return api.WrapError(
			err,
			api.NewSentinelHttpError(http.StatusBadRequest, headerRefused.message()),
		)
	}

	if errors.Is(err, errScreenshotTooLarge) {
		return api.WrapError(
			err,
			api.NewSentinelHttpError(http.StatusBadRequest, "The screenshot is too large for Chromium: lower 'width', 'height' or 'deviceScaleFactor', shorten the page, or capture a part of it with 'clip' or 'selector'"),
		)
	}

	if errors.Is(err, ErrScreenshotFailed) {
		return api.WrapError(
			err,
			api.NewSentinelHttpError(http.StatusBadRequest, "Chromium failed to capture the screenshot; this usually happens when it is too large: lower 'width', 'height' or 'deviceScaleFactor'"),
		)
	}

	// A wait the request's time limit ended did not fail on its value: it
	// answers the API's timeout status, naming the field and the value.
	var waitTimeout *waitTimeoutError
	if errors.As(err, &waitTimeout) {
		return api.WrapError(
			err,
			api.NewSentinelHttpError(http.StatusServiceUnavailable, waitTimeout.message(limit)),
		)
	}

	if errors.Is(err, ErrInvalidEvaluationExpression) {
		if options.WaitForExpression == "" {
			// We do not expect the 'waitForWindowStatus' form field to return
			// an ErrInvalidEvaluationExpression error. In such a scenario,
			// we return a 500.
			return err
		}

		return api.WrapError(
			err,
			api.NewSentinelHttpError(
				http.StatusBadRequest,
				fmt.Sprintf("The expression '%s' (waitForExpression) returned an exception or undefined", options.WaitForExpression),
			),
		)
	}

	if errors.Is(err, ErrInvalidSelectorQuery) {
		if options.WaitForSelector == "" {
			// We only expect to see this error if the user specified a selector.
			// If they didn't and we still generated the error, return a 500.
			return err
		}

		return api.WrapError(
			err,
			api.NewSentinelHttpError(
				http.StatusBadRequest,
				fmt.Sprintf("The selector '%s' (waitForSelector) returned an exception or undefined", options.WaitForSelector),
			),
		)
	}

	if errors.Is(err, ErrInvalidHttpStatusCode) {
		return api.WrapError(
			err,
			api.NewSentinelHttpError(
				http.StatusConflict,
				fmt.Sprintf("Invalid HTTP status code from the main page: %s", strings.ReplaceAll(err.Error(), fmt.Sprintf(": %s", ErrInvalidHttpStatusCode.Error()), "")),
			),
		)
	}

	if errors.Is(err, ErrInvalidResourceHttpStatusCode) {
		return api.WrapError(
			err,
			api.NewSentinelHttpError(
				http.StatusConflict,
				fmt.Sprintf("Invalid HTTP status code from resources:\n%s", strings.ReplaceAll(err.Error(), fmt.Sprintf(": %s", ErrInvalidResourceHttpStatusCode.Error()), "")),
			),
		)
	}

	if errors.Is(err, ErrConsoleExceptions) {
		return api.WrapError(
			err,
			api.NewSentinelHttpError(
				http.StatusConflict,
				fmt.Sprintf("Chromium console exceptions:\n%s", strings.ReplaceAll(err.Error(), ErrConsoleExceptions.Error(), "")),
			),
		)
	}

	if errors.Is(err, ErrConsoleMessages) {
		return api.WrapError(
			err,
			api.NewSentinelHttpError(
				http.StatusConflict,
				fmt.Sprintf("Chromium console messages:\n%s", strings.TrimSuffix(err.Error(), fmt.Sprintf(": %s", ErrConsoleMessages.Error()))),
			),
		)
	}

	if errors.Is(err, ErrLoadingFailed) {
		return api.WrapError(
			err,
			api.NewSentinelHttpError(
				http.StatusBadRequest,
				fmt.Sprintf("Chromium returned %v", err),
			),
		)
	}

	if errors.Is(err, ErrResourceLoadingFailed) {
		return api.WrapError(
			err,
			api.NewSentinelHttpError(
				http.StatusConflict,
				fmt.Sprintf("Chromium failed to load resources: %v", strings.ReplaceAll(err.Error(), fmt.Sprintf(": %s", ErrResourceLoadingFailed.Error()), "")),
			),
		)
	}

	return err
}

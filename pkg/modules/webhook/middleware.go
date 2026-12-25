package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/go-retryablehttp"
	"github.com/labstack/echo/v5"
	"golang.org/x/net/http/httpguts"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

type sendOutputFileParams struct {
	ctx                 *api.Context
	outputPath          string
	extraHttpHeaders    map[string]string
	correlationIdHeader string
	correlationId       string
	client              *client
	handleError         func(error)
}

func webhookMiddleware(w *Webhook) api.Middleware {
	return api.Middleware{
		Stack: api.MultipartStack,
		Handler: func() echo.MiddlewareFunc {
			return func(next echo.HandlerFunc) echo.HandlerFunc {
				sendOutputFile := func(params sendOutputFileParams) {
					contentType, size, err := describeOutputFile(params.outputPath)
					if err != nil {
						params.handleError(fmt.Errorf("describe output file: %w", err))
						return
					}

					headers := params.ctx.OutputHeaders()
					if headers == nil {
						headers = make(map[string]string)
					}
					headers[echo.HeaderContentType] = contentType
					headers[echo.HeaderContentLength] = strconv.FormatInt(size, 10)
					headers[params.correlationIdHeader] = params.correlationId
					_, ok := params.extraHttpHeaders[echo.HeaderContentDisposition]
					if !ok {
						headers[echo.HeaderContentDisposition] = api.ContentDisposition(params.ctx.OutputFilename(params.outputPath))
					}

					body := func() (io.Reader, error) {
						// The http package sends any other body without content
						// chunked, which a presigned upload URL may refuse.
						if size == 0 {
							return http.NoBody, nil
						}

						return os.Open(params.outputPath)
					}

					err = params.client.send(params.ctx, body, headers)
					if err != nil {
						params.handleError(fmt.Errorf("send output file to webhook: %w", err))
						return
					}

					// The event carries no file, and may take minutes.
					params.ctx.KeepOnly()

					params.client.sendEvent(params.ctx, params.correlationIdHeader, params.correlationId, map[string]any{
						"event":         "webhook.success",
						"correlationId": params.correlationId,
						"timestamp":     time.Now().UTC().Format(time.RFC3339Nano),
					})
				}

				return func(c *echo.Context) error {
					webhookUrl := c.Request().Header.Get("Gotenberg-Webhook-Url")
					if webhookUrl == "" {
						// An events URL alone would be ignored, and the client
						// would get the output in the response instead.
						if c.Request().Header.Get("Gotenberg-Webhook-Events-Url") != "" {
							return api.WrapError(
								errors.New("empty webhook URL"),
								api.NewSentinelHttpError(http.StatusBadRequest, "The 'Gotenberg-Webhook-Url' header is required with 'Gotenberg-Webhook-Events-Url'"),
							)
						}

						// No webhook URL, call the next middleware in the chain.
						return next(c)
					}

					// A route that answers JSON directly has no output file to
					// deliver: refuse the request rather than answer 204 and
					// report the failure to the events URL.
					if api.RouteAnswersDirectly(c) {
						return api.WrapError(
							errors.New("webhook on a route without output files"),
							api.NewSentinelHttpError(
								http.StatusBadRequest,
								"The 'Gotenberg-Webhook-Url' and 'Gotenberg-Webhook-Events-Url' headers do not apply to this route: it answers JSON directly, which a webhook cannot deliver. Send the request without them",
							),
						)
					}

					ctx := c.Get("context").(*api.Context)
					cancel := c.Get("cancel").(context.CancelFunc)

					// The events URL receives the outcome, including errors.
					webhookEventsUrl := c.Request().Header.Get("Gotenberg-Webhook-Events-Url")
					if webhookEventsUrl == "" {
						return api.WrapError(
							errors.New("empty webhook events URL"),
							api.NewSentinelHttpError(http.StatusBadRequest, "The 'Gotenberg-Webhook-Events-Url' header is required with 'Gotenberg-Webhook-Url'"),
						)
					}

					// The filters let non-HTTP schemes through, for Chromium's sake.
					// A webhook only speaks HTTP.
					err := requireWebURL("Gotenberg-Webhook-Url", webhookUrl)
					if err != nil {
						return err
					}

					err = requireWebURL("Gotenberg-Webhook-Events-Url", webhookEventsUrl)
					if err != nil {
						return err
					}

					deadline, ok := ctx.Deadline()
					if !ok {
						return errors.New("context has no deadline")
					}

					// Let's check if the webhook URLs are acceptable according to the
					// outbound policy.
					err = w.outbound.Filter(ctx, webhookUrl, deadline)
					if err != nil {
						return fmt.Errorf("filter webhook URL: %w", unresolvableHostError("Gotenberg-Webhook-Url", err))
					}

					// Let's check the HTTP methods for calling the webhook URLs.
					methodFromHeader := func(header string) (string, error) {
						method := c.Request().Header.Get(header)

						if method == "" {
							return http.MethodPost, nil
						}

						method = strings.ToUpper(method)

						switch method {
						case http.MethodPost:
							return method, nil
						case http.MethodPatch:
							return method, nil
						case http.MethodPut:
							return method, nil
						}

						return "", api.WrapError(
							fmt.Errorf("webhook method '%s' is not '%s', '%s' or '%s'", method, http.MethodPost, http.MethodPatch, http.MethodPut),
							api.NewSentinelHttpError(
								http.StatusBadRequest,
								fmt.Sprintf("Invalid '%s' header value: expected '%s', '%s' or '%s', but got '%s'", header, http.MethodPost, http.MethodPatch, http.MethodPut, method),
							),
						)
					}

					webhookMethod, err := methodFromHeader("Gotenberg-Webhook-Method")
					if err != nil {
						return fmt.Errorf("get method to use for webhook: %w", err)
					}

					// What about extra HTTP headers?
					var extraHttpHeaders map[string]string

					extraHttpHeadersJson := c.Request().Header.Get("Gotenberg-Webhook-Extra-Http-Headers")
					if extraHttpHeadersJson != "" {
						extraHttpHeaders, err = parseExtraHttpHeaders(extraHttpHeadersJson)
						if err != nil {
							return api.WrapError(
								fmt.Errorf("parse webhook extra HTTP headers: %w", err),
								api.NewSentinelHttpError(http.StatusBadRequest, fmt.Sprintf("Invalid 'Gotenberg-Webhook-Extra-Http-Headers' header value: %s", err)),
							)
						}
					}

					err = w.outbound.Filter(ctx, webhookEventsUrl, deadline)
					if err != nil {
						return fmt.Errorf("filter webhook events URL: %w", unresolvableHostError("Gotenberg-Webhook-Events-Url", err))
					}

					// Retrieve values from [echo.Context] before it gets recycled.
					// See https://github.com/gotenberg/gotenberg/issues/1000.
					startTime := c.Get("startTime").(time.Time)
					correlationIdHeader := c.Get("correlationIdHeader").(string)
					correlationId := c.Get("correlationId").(string)

					// Each attempt of a delivery gets its own HTTP client span.
					httpClient := w.outbound.NewHttpClient(w.clientTimeout)
					httpClient.Transport = gotenberg.NewTracingTransport(httpClient.Transport)

					client := &client{
						url:              webhookUrl,
						method:           webhookMethod,
						eventsUrl:        webhookEventsUrl,
						extraHttpHeaders: extraHttpHeaders,
						startTime:        startTime,
						deliveryTimeout:  w.deliveryTimeout(),

						client: &retryablehttp.Client{
							HTTPClient:   httpClient,
							RetryMax:     w.maxRetry,
							RetryWaitMin: w.retryMinWait,
							RetryWaitMax: w.retryMaxWait,
							Logger:       gotenberg.NewLeveledLogger(ctx.Log()),
							CheckRetry:   retryablehttp.DefaultRetryPolicy,
							// Not DefaultBackoff: it returns a remote Retry-After
							// verbatim, ignoring --webhook-retry-max-wait (env
							// WEBHOOK_RETRY_MAX_WAIT).
							Backoff:      gotenberg.ClampedBackoff,
							ErrorHandler: giveUp,
						},
						logger: ctx.Log(),
					}

					// This method parses an "asynchronous" error, logs it, and
					// sends it to the events URL with its status and message.
					handleError := func(err error) {
						// The event carries no file, and may take minutes.
						ctx.KeepOnly()

						status, message := api.ParseRequestError(ctx, err)

						// The access record of the request holds the 204 alone.
						// A mistake of the client is no error of the server.
						level := slog.LevelError
						if status < http.StatusInternalServerError {
							level = slog.LevelWarn
						}
						ctx.Log().LogAttrs(ctx, level, err.Error(), slog.Int("status", status))

						client.sendEvent(ctx, correlationIdHeader, correlationId, map[string]any{
							"event":         "webhook.error",
							"correlationId": correlationId,
							"timestamp":     time.Now().UTC().Format(time.RFC3339Nano),
							"error": map[string]any{
								"status":  status,
								"message": message,
							},
						})
					}

					// The downstream chain writes into a detached response, never
					// the client's: the client only ever gets the 204 below, and the
					// outcome goes to the webhook URLs. See api.NewDetachedContext.
					detached := api.NewDetachedContext(c, "logger", "context", "correlationId", "correlationIdHeader", "startTime")

					process := func() {
						err := next(detached)
						if errors.Is(err, api.ErrNoOutputFile) {
							handleError(api.WrapError(
								fmt.Errorf("%w - the webhook middleware cannot handle the result of this route", err),
								api.NewSentinelHttpError(
									http.StatusBadRequest,
									"The webhook middleware can only work with multipart/form-data routes that results in output files",
								),
							))
							return
						}
						if err != nil {
							handleError(err)
							return
						}

						outputPath, err := ctx.BuildOutputFile()
						if err != nil {
							handleError(fmt.Errorf("build output file: %w", err))
							return
						}

						sendOutputFile(sendOutputFileParams{
							ctx:                 ctx,
							outputPath:          outputPath,
							extraHttpHeaders:    extraHttpHeaders,
							correlationIdHeader: correlationIdHeader,
							correlationId:       correlationId,
							client:              client,
							handleError:         handleError,
						})
					}

					if w.enableSyncMode {
						process()

						err = c.NoContent(http.StatusNoContent)
						if err != nil {
							return fmt.Errorf("send response: %w", err)
						}

						// The response is out: contextMiddleware must only clean up.
						return api.ErrNoOutputFile
					}

					cancel = detachAsyncContext(ctx, cancel)

					w.asyncCount.Add(1)
					go func() {
						defer cancel()
						defer w.asyncCount.Add(-1)

						// Defense in depth: a panic escaping the downstream chain
						// reaches the events URL and leaves the process running.
						defer func() {
							r := recover()
							if r == nil {
								return
							}
							handleError(fmt.Errorf("webhook goroutine panic: %v", r))
						}()

						process()
					}()

					return api.ErrAsyncProcess
				}
			}
		}(),
	}
}

// describeOutputFile returns the media type of the output file at path, from
// its first bytes, and its size. The file may be empty, such as the text of a
// PDF that has none.
func describeOutputFile(path string) (contentType string, size int64, err error) {
	file, err := os.Open(path)
	if err != nil {
		return "", 0, fmt.Errorf("open file: %w", err)
	}
	defer func() {
		_ = file.Close()
	}()

	// [http.DetectContentType] considers 512 bytes at most.
	header, err := io.ReadAll(io.LimitReader(file, 512))
	if err != nil {
		return "", 0, fmt.Errorf("read header of file: %w", err)
	}

	stat, err := file.Stat()
	if err != nil {
		return "", 0, fmt.Errorf("get stat of file: %w", err)
	}

	return http.DetectContentType(header), stat.Size(), nil
}

// parseExtraHttpHeaders reads the JSON object of the
// Gotenberg-Webhook-Extra-Http-Headers header. It returns the names in their
// canonical form, as a header name has no case. Its error is for the client.
func parseExtraHttpHeaders(value string) (map[string]string, error) {
	const want = `want a JSON object of strings such as {"X-Header":"value"}`

	var sent map[string]string
	err := json.Unmarshal([]byte(value), &sent)

	// Any other error names Go types.
	var syntaxErr *json.SyntaxError
	if errors.As(err, &syntaxErr) {
		return nil, fmt.Errorf("%s: %w", want, err)
	}
	if err != nil {
		return nil, errors.New(want)
	}

	headers := make(map[string]string, len(sent))
	// Sorted, so that the same one of two spellings of a name always wins.
	for _, name := range slices.Sorted(maps.Keys(sent)) {
		if !httpguts.ValidHeaderFieldName(name) || !httpguts.ValidHeaderFieldValue(sent[name]) {
			return nil, fmt.Errorf("the header '%s' has a name or a value no request can carry", name)
		}

		headers[http.CanonicalHeaderKey(name)] = sent[name]
	}

	return headers, nil
}

// unresolvableHostError answers a URL of header whose host does not resolve
// with a 400 naming both, as a resolution failure reveals nothing of the
// filters. It returns any other error, a policy refusal among them, as is: the
// client gets a generic 403 for those. The answer wraps the resolver's error
// alone, so that its 400 is not read as a filtered URL's 403.
func unresolvableHostError(header string, err error) error {
	var unresolvable *gotenberg.UnresolvableHostError
	if !errors.As(err, &unresolvable) {
		return err
	}

	return api.WrapError(
		fmt.Errorf("resolve host %q: %w", unresolvable.Host, unresolvable.Err),
		api.NewSentinelHttpError(http.StatusBadRequest, fmt.Sprintf("Invalid '%s' header: the host '%s' does not resolve", header, unresolvable.Host)),
	)
}

// requireWebURL answers a URL of header that is no absolute http or https URL
// with a host with a 400 naming both. Neither the filters nor the URL, which
// may hold credentials, appear in it.
func requireWebURL(header, rawURL string) error {
	err := gotenberg.RequireWebURL(rawURL)
	if err == nil {
		return nil
	}

	return api.WrapError(
		fmt.Errorf("check %s: %w", header, err),
		api.NewSentinelHttpError(
			http.StatusBadRequest,
			fmt.Sprintf("Invalid '%s' header: want an absolute URL with an http or https scheme and a host, such as https://example.com/upload", header),
		),
	)
}

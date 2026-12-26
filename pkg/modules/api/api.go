package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/alexliesenfeld/health"
	"github.com/labstack/echo/v5"
	flag "github.com/spf13/pflag"
	"golang.org/x/sync/errgroup"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
)

func init() {
	gotenberg.MustRegisterModule(new(Api))
}

// Api is a module that provides an HTTP server. Other modules may add routes,
// middlewares or health checks.
type Api struct {
	port                             int
	bindIp                           string
	tlsCertFile                      string
	tlsKeyFile                       string
	startTimeout                     time.Duration
	bodyLimit                        gotenberg.Limit
	timeout                          time.Duration
	rootPath                         string
	correlationIdHeader              string
	basicAuthUsername                string
	basicAuthPassword                string
	oidcEnabled                      bool
	oidcIssuer                       string
	oidcAudience                     string
	oidcJwksUrl                      string
	downloadFromCfg                  downloadFromConfig
	archiveCfg                       archiveConfig
	disableHealthCheckRouteTelemetry bool
	disableRootRouteTelemetry        bool
	disableDebugRouteTelemetry       bool
	disableVersionRouteTelemetry     bool
	enableDebugRoute                 bool

	routes              []Route
	externalMiddlewares []Middleware
	healthChecks        []health.CheckerOption
	readyFn             []func(context.Context) error
	asyncCounters       []AsynchronousCounter
	fs                  *gotenberg.FileSystem
	logger              *slog.Logger
	srv                 *echo.Echo

	// server is the [http.Server] that [echo.StartConfig] serves, kept so Stop
	// can drain it within its own deadline: Echo's graceful shutdown uses a
	// fixed timeout instead. stopping tells a server about to serve that Stop
	// already ran. serveDone closes once serving ended.
	serverMu  sync.Mutex
	server    *http.Server
	stopping  bool
	serveDone chan struct{}

	// listenAddr is the address the server listens on, once Start returned.
	listenAddr string
}

// archiveConfig bounds the zip archives the "archives" form field unpacks.
type archiveConfig struct {
	maxEntries int
	maxRatio   int64
}

type downloadFromConfig struct {
	outbound       gotenberg.OutboundPolicy
	maxRetry       int
	maxConcurrency int
	maxEntries     int
	disable        bool
}

// Router is a module interface that adds routes to the [Api].
type Router interface {
	Routes() ([]Route, error)
}

// Route represents a route from a [Router].
type Route struct {
	// Method is the HTTP method of the route (i.e., GET, POST, etc.).
	// Required.
	Method string

	// Path is the sub path of the route. Must start with a slash.
	// Required.
	Path string

	// IsMultipart tells if the route is "multipart/form-data".
	// Optional.
	IsMultipart bool

	// DisableTelemetry disables telemetry (logging, tracing, metrics) for
	// this route.
	// Optional.
	DisableTelemetry bool

	// AnswersDirectly tells that a multipart route answers with a value it
	// sets with [Context.SetAnswer], sent as JSON, rather than producing
	// output files. Middlewares that deliver output files elsewhere, such as
	// the webhook, read it with [RouteAnswersDirectly] to refuse the request
	// before it runs.
	// Optional.
	AnswersDirectly bool

	// Handler is the function that handles the request. The handler of a
	// multipart route never writes the response: it registers output files
	// with [Context.AddOutputPaths], or sets an answer with
	// [Context.SetAnswer], and the API sends them. It runs under a hard
	// timeout, on an [echo.Context] whose response is discarded. The handler
	// of any other route writes its response itself.
	// Required.
	Handler echo.HandlerFunc
}

// MiddlewareProvider is a module interface that adds middlewares to the [Api].
type MiddlewareProvider interface {
	Middlewares() ([]Middleware, error)
}

// MiddlewareStack is a type that helps to determine in which stack the
// middlewares provided by the [MiddlewareProvider] modules should be located.
type MiddlewareStack uint32

const (
	// DefaultStack runs the middleware after routing, on every route.
	DefaultStack MiddlewareStack = iota
	// PreRouterStack runs the middleware before routing, on every request.
	PreRouterStack
	// MultipartStack runs the middleware on the multipart/form-data routes
	// only, after the [Context] is built.
	MultipartStack
)

// MiddlewarePriority is a type that helps to determine the execution order of
// middlewares provided by the [MiddlewareProvider] modules in a stack.
type MiddlewarePriority uint32

// The priorities, from the last middleware of a stack to run to the first.
const (
	VeryLowPriority MiddlewarePriority = iota
	LowPriority
	MediumPriority
	HighPriority
	VeryHighPriority
)

// Middleware is a middleware that can be added to the [Api]'s middlewares
// chain.
//
//	middleware := Middleware{
//	  Handler: func() echo.MiddlewareFunc {
//	    return func(next echo.HandlerFunc) echo.HandlerFunc {
//	      return func(c *echo.Context) error {
//	        rootPath := c.Get("rootPath").(string)
//	        healthURI := fmt.Sprintf("%shealth", rootPath)
//
//	        // Skip the middleware if health check URI.
//	        if c.Request().RequestURI == healthURI {
//	          // Call the next middleware in the chain.
//	          return next(c)
//	        }
//
//	        // Your middleware process.
//	        // ...
//
//	        // Call the next middleware in the chain.
//	        return next(c)
//	      }
//	    }
//	  }(),
//	}
type Middleware struct {
	// Stack tells in which stack the middleware should be located.
	// Default to [DefaultStack].
	// Optional.
	Stack MiddlewareStack

	// Priority tells if the middleware should be positioned high or not in
	// its stack.
	// Default to [VeryLowPriority].
	// Optional.
	Priority MiddlewarePriority

	// Handler is the function of the middleware.
	// Required.
	Handler echo.MiddlewareFunc
}

// HealthChecker is a module interface that allows adding health checks to the
// API.
//
// See https://github.com/alexliesenfeld/health for more details.
type HealthChecker interface {
	Checks() ([]health.CheckerOption, error)
	// Ready blocks until the module is ready, or until ctx is done.
	Ready(ctx context.Context) error
}

// AsynchronousCounter is a module interface that returns the number of active
// asynchronous requests.
//
// See https://github.com/gotenberg/gotenberg/issues/1022.
type AsynchronousCounter interface {
	AsyncCount() int64
}

// The environment variables that hold the credentials of basic
// authentication.
const (
	basicAuthUsernameEnvVar = "GOTENBERG_API_BASIC_AUTH_USERNAME"
	basicAuthPasswordEnvVar = "GOTENBERG_API_BASIC_AUTH_PASSWORD" //nolint:gosec
)

// The flags that bound the start of the engines the API waits for.
const (
	chromiumStartTimeoutFlag    = "chromium-start-timeout"
	libreOfficeStartTimeoutFlag = "libreoffice-start-timeout"
)

// minStartTimeout is the least the API waits for the modules to be ready,
// unless --api-start-timeout (API_START_TIMEOUT) says otherwise.
const minStartTimeout = 30 * time.Second

// startTimeout returns how long the API waits for the modules to be ready:
// what --api-start-timeout (API_START_TIMEOUT) says or, by default, as long as
// the slowest engine may take, and never under [minStartTimeout].
func startTimeout(flags *gotenberg.ParsedFlags) time.Duration {
	if flags.Changed("api-start-timeout") {
		return flags.MustDuration("api-start-timeout")
	}

	timeout := minStartTimeout
	for _, name := range []string{chromiumStartTimeoutFlag, libreOfficeStartTimeoutFlag} {
		// A binary may hold one engine only.
		if flags.Lookup(name) != nil {
			timeout = max(timeout, flags.MustDuration(name))
		}
	}

	return timeout
}

// Descriptor returns an [Api]'s module descriptor.
func (a *Api) Descriptor() gotenberg.ModuleDescriptor {
	return gotenberg.ModuleDescriptor{
		ID: "api",
		FlagSet: func() *flag.FlagSet {
			fs := flag.NewFlagSet("api", flag.ExitOnError)
			fs.Int("api-port", 3000, "Set the port on which the API should listen")
			fs.String("api-port-from-env", "", "Set the environment variable with the port on which the API should listen - override the default port")
			fs.String("api-bind-ip", "", "Set the IP address the API should bind to for incoming connections")
			fs.String("api-tls-cert-file", "", "Path to the TLS/SSL certificate file - for HTTPS support")
			fs.String("api-tls-key-file", "", "Path to the TLS/SSL key file - for HTTPS support")
			fs.Duration("api-start-timeout", minStartTimeout, "Set the time limit for the API to start")
			fs.Duration("api-timeout", time.Duration(30)*time.Second, "Set the time limit for requests")
			gotenberg.AddLimitFlag(fs, "api-body-limit", gotenberg.LimitFlag{Unit: gotenberg.SizeLimit, Default: "none", AllowNone: true}, "Largest request: its files, what its archives unpack to and what downloadFrom fetches, together. Past it: 413. Give a size such as 50MB or 1GiB, or none")
			fs.Int("api-archive-max-entries", 10000, "Set the maximum number of entries of a zip archive sent in the archives form field. Past it: 400")
			fs.Int64("api-archive-max-ratio", 100, "Set how many times its own size a zip archive sent in the archives form field may unpack to - guards against zip bombs. Past it: 400")
			fs.String("api-root-path", "/", "Set the root path of the API - for service discovery via URL paths")
			fs.String("api-correlation-id-header", "Gotenberg-Trace", "Set the header name to use for identifying requests")
			fs.Bool("api-enable-basic-auth", false, "Enable basic authentication - will look for the GOTENBERG_API_BASIC_AUTH_USERNAME and GOTENBERG_API_BASIC_AUTH_PASSWORD environment variables")
			fs.Bool("api-enable-oidc-auth", false, "Enable OIDC bearer token authentication - mutually exclusive with basic authentication")
			fs.String("api-oidc-issuer", "", "Set the OIDC issuer URL, e.g. https://tenant.example.com/ - the token 'iss' claim must match")
			fs.String("api-oidc-audience", "", "Set the expected OIDC audience - the token 'aud' claim must contain it")
			fs.String("api-oidc-jwks-url", "", "Set the OIDC JWKS URL - discovered from the issuer's well-known configuration when empty")
			fs.StringSlice("api-download-from-allow-list", []string{}, `Set the allowed URLs for the download from feature using regular expressions - supports multiple values. A match bypasses --api-download-from-deny-private-ips (API_DOWNLOAD_FROM_DENY_PRIVATE_IPS) and --api-download-from-deny-public-ips (API_DOWNLOAD_FROM_DENY_PUBLIC_IPS), so terminate the host or the pattern also matches suffix hosts, for example ^https?://internal\.svc(:|/|$)`)
			fs.StringSlice("api-download-from-deny-list", []string{}, "Set the denied URLs for the download from feature using regular expressions - supports multiple values")
			fs.Bool("api-download-from-deny-private-ips", false, "Reject downloadFrom URLs whose host resolves to a non-public IP address (loopback, RFC1918, link-local, unique-local). Enable on deployments that accept untrusted downloadFrom sources to mitigate SSRF against internal services")
			fs.Bool("api-download-from-deny-public-ips", false, "Reject downloadFrom URLs whose host resolves to a public IP address. Enable on air-gapped or data-governed deployments to prevent downloads from reaching the public internet")
			fs.Bool("api-download-from-enable-environment-proxy", false, "Route downloadFrom fetches through the proxy defined by the standard HTTP_PROXY, HTTPS_PROXY, and NO_PROXY variables, including credentials")
			fs.Int("api-download-from-max-retry", 4, "Set the maximum number of retries for the download from feature")
			gotenberg.AddLimitFlag(fs, "api-download-from-max-concurrency", gotenberg.LimitFlag{Unit: gotenberg.CountLimit, Default: "10", AllowNone: true, Max: math.MaxInt}, "Most downloadFrom entries a request fetches at once; the others wait. Give a number, or none. --api-disable (API_DISABLE) with the value download-from turns downloadFrom off")
			gotenberg.AddLimitFlag(fs, "api-download-from-max-entries", gotenberg.LimitFlag{Unit: gotenberg.CountLimit, Default: "none", AllowNone: true, Max: math.MaxInt}, "Most downloadFrom entries in a request. Past it: 400. Give a number, or none. --api-disable (API_DISABLE) with the value download-from turns downloadFrom off")
			fs.Bool("api-disable-download-from", false, "Disable the download from feature")
			fs.Bool("api-disable-health-check-route-telemetry", true, "Disable telemetry for health check route")
			fs.Bool("api-disable-root-route-telemetry", true, "Disable telemetry for the root route")
			fs.Bool("api-disable-debug-route-telemetry", true, "Disable telemetry for the debug route")
			fs.Bool("api-disable-version-route-telemetry", true, "Disable telemetry for the version route")
			fs.Bool("api-enable-system-routes-telemetry", false, "Enable telemetry (access logs, traces and metrics) for the health check, root, debug and version routes")
			fs.Bool("api-enable-debug-route", false, "Enable the debug route")

			gotenberg.DeprecateFlagWithoutReplacement(fs, "api-start-timeout", "the API waits for as long as the engines it starts may take: "+gotenberg.FlagAndEnvVar(chromiumStartTimeoutFlag)+" and "+gotenberg.FlagAndEnvVar(libreOfficeStartTimeoutFlag))
			gotenberg.DeprecateFlagWithoutReplacement(fs, "api-enable-basic-auth", "but keep it in this one: the next one turns basic authentication on when "+basicAuthUsernameEnvVar+" and "+basicAuthPasswordEnvVar+" are set")
			gotenberg.DeprecateFlagWithoutReplacement(fs, "api-enable-oidc-auth", "but keep it in this one: the next one turns OIDC authentication on when "+gotenberg.FlagAndEnvVar("api-oidc-issuer")+" is set")
			gotenberg.DeprecateDisableFlag(fs, gotenberg.FeatureDownloadFrom)
			for _, route := range []string{"health-check", "root", "debug", "version"} {
				gotenberg.DeprecateFlag(fs, "api-disable-"+route+"-route-telemetry", gotenberg.FlagAndEnvVar("api-enable-system-routes-telemetry"))
			}
			gotenberg.AddModuleOutboundFlags(fs, "api-download-from", "the downloadFrom requests")

			return fs
		}(),
		New: func() gotenberg.Module { return new(Api) },
	}
}

// Provision sets the module properties.
func (a *Api) Provision(ctx *gotenberg.Context) error {
	flags := ctx.ParsedFlags()
	a.port = flags.MustInt("api-port")
	a.bindIp = flags.MustString("api-bind-ip")
	a.tlsCertFile = flags.MustString("api-tls-cert-file")
	a.tlsKeyFile = flags.MustString("api-tls-key-file")
	a.startTimeout = startTimeout(&flags)
	a.timeout = flags.MustDuration("api-timeout")
	a.bodyLimit = flags.MustLimit("api-body-limit")
	a.rootPath = flags.MustString("api-root-path")
	a.correlationIdHeader = flags.MustString("api-correlation-id-header")
	a.archiveCfg = archiveConfig{
		maxEntries: flags.MustInt("api-archive-max-entries"),
		maxRatio:   flags.MustInt64("api-archive-max-ratio"),
	}

	err := registerMediaTypes()
	if err != nil {
		return fmt.Errorf("register media types: %w", err)
	}

	outbound, err := gotenberg.NewOutboundPolicy(&flags, "api-download-from")
	if err != nil {
		return fmt.Errorf("create outbound policy: %w", err)
	}

	a.downloadFromCfg = downloadFromConfig{
		outbound:       outbound,
		maxRetry:       flags.MustInt("api-download-from-max-retry"),
		maxConcurrency: int(flags.MustLimit("api-download-from-max-concurrency").Value),
		maxEntries:     int(flags.MustLimit("api-download-from-max-entries").Value),
		disable:        flags.Disabled(gotenberg.FeatureDownloadFrom),
	}
	systemRoutesTelemetry := flags.MustBool("api-enable-system-routes-telemetry")
	a.disableHealthCheckRouteTelemetry = !systemRoutesTelemetry && flags.MustBool("api-disable-health-check-route-telemetry")
	a.disableRootRouteTelemetry = !systemRoutesTelemetry && flags.MustBool("api-disable-root-route-telemetry")
	a.disableDebugRouteTelemetry = !systemRoutesTelemetry && flags.MustBool("api-disable-debug-route-telemetry")
	a.disableVersionRouteTelemetry = !systemRoutesTelemetry && flags.MustBool("api-disable-version-route-telemetry")
	a.enableDebugRoute = flags.MustBool("api-enable-debug-route")

	// Port from env?
	portEnvVar := flags.MustString("api-port-from-env")
	if portEnvVar != "" {
		port, err := gotenberg.IntEnv(portEnvVar)
		if err != nil {
			return fmt.Errorf("get API port from env: %w", err)
		}
		a.port = port
	}

	// Enable basic auth?
	enableBasicAuth := flags.MustBool("api-enable-basic-auth")
	if enableBasicAuth {
		basicAuthUsername, err := gotenberg.StringEnv(basicAuthUsernameEnvVar)
		if err != nil {
			return fmt.Errorf("get basic auth username from env: %w", err)
		}
		basicAuthPassword, err := gotenberg.StringEnv(basicAuthPasswordEnvVar)
		if err != nil {
			return fmt.Errorf("get basic auth password from env: %w", err)
		}
		a.basicAuthUsername = basicAuthUsername
		a.basicAuthPassword = basicAuthPassword
	}

	// Enable OIDC auth? The flags are populated from their API_OIDC_* env vars
	// by the CLI, so no manual environment lookup is needed here.
	a.oidcEnabled = flags.MustBool("api-enable-oidc-auth")
	if a.oidcEnabled {
		a.oidcIssuer = flags.MustString("api-oidc-issuer")
		a.oidcAudience = flags.MustString("api-oidc-audience")
		a.oidcJwksUrl = flags.MustString("api-oidc-jwks-url")
	}

	// Get routes from modules.
	mods, err := ctx.Modules(new(Router))
	if err != nil {
		return fmt.Errorf("get routers: %w", err)
	}

	routers := make([]Router, len(mods))
	for i, router := range mods {
		routers[i] = router.(Router)
	}

	for _, router := range routers {
		routes, err := router.Routes()
		if err != nil {
			return fmt.Errorf("get routes: %w", err)
		}

		a.routes = append(a.routes, routes...)
	}

	// Get middlewares from modules.
	mods, err = ctx.Modules(new(MiddlewareProvider))
	if err != nil {
		return fmt.Errorf("get middleware providers: %w", err)
	}

	middlewareProviders := make([]MiddlewareProvider, len(mods))
	for i, middlewareProvider := range mods {
		middlewareProviders[i] = middlewareProvider.(MiddlewareProvider)
	}

	for _, middlewareProvider := range middlewareProviders {
		middlewares, err := middlewareProvider.Middlewares()
		if err != nil {
			return fmt.Errorf("get middlewares: %w", err)
		}

		a.externalMiddlewares = append(a.externalMiddlewares, middlewares...)
	}

	// Sort middlewares by priority.
	sort.Slice(a.externalMiddlewares, func(i, j int) bool {
		return a.externalMiddlewares[i].Priority > a.externalMiddlewares[j].Priority
	})

	// Get health checks from modules.
	mods, err = ctx.Modules(new(HealthChecker))
	if err != nil {
		return fmt.Errorf("get health checkers: %w", err)
	}

	healthCheckers := make([]HealthChecker, len(mods))
	for i, healthChecker := range mods {
		healthCheckers[i] = healthChecker.(HealthChecker)
	}

	for _, healthChecker := range healthCheckers {
		checks, err := healthChecker.Checks()
		if err != nil {
			return fmt.Errorf("get health checks: %w", err)
		}

		a.healthChecks = append(a.healthChecks, checks...)
		a.readyFn = append(a.readyFn, healthChecker.Ready)
	}

	// Get asynchronous counters.
	mods, err = ctx.Modules(new(AsynchronousCounter))
	if err != nil {
		return fmt.Errorf("get asynchronous counters: %w", err)
	}

	a.asyncCounters = make([]AsynchronousCounter, len(mods))
	for i, asyncCounter := range mods {
		a.asyncCounters[i] = asyncCounter.(AsynchronousCounter)
	}

	// Logger.
	a.logger = gotenberg.Logger(a)

	a.warnInsecureDebugRoute()
	a.warnUnusedCredentials(flags.MustString("api-oidc-issuer"))

	// File system.
	a.fs = gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll))

	return nil
}

// warnInsecureDebugRoute logs a warning when the debug route is reachable
// without authentication.
//
// The route reports the resolved configuration of every module, which is
// useful to an operator and equally useful to anyone else who can reach it.
// This warns rather than refuses: an operator may sit behind a gateway that
// authenticates on Gotenberg's behalf, and failing startup would break them.
func (a *Api) warnInsecureDebugRoute() {
	if !a.enableDebugRoute || a.basicAuthUsername != "" || a.oidcEnabled {
		return
	}
	if a.logger == nil {
		return
	}

	a.logger.WarnContext(
		context.Background(),
		"--api-enable-debug-route (API_ENABLE_DEBUG_ROUTE) is enabled but no authentication is configured, so anyone who can reach Gotenberg can read its configuration. Set --api-enable-basic-auth (API_ENABLE_BASIC_AUTH) with GOTENBERG_API_BASIC_AUTH_USERNAME and GOTENBERG_API_BASIC_AUTH_PASSWORD, set --api-enable-oidc-auth (API_ENABLE_OIDC_AUTH), or disable the route.",
		slog.String("flag", "--api-enable-debug-route"),
		slog.String("env", "API_ENABLE_DEBUG_ROUTE"),
	)
}

// warnUnusedCredentials logs a warning when the credentials of an
// authentication are set and the flag that turns it on is not: the API answers
// anyone, which is easy to miss, and the next major version of Gotenberg turns
// the authentication on.
func (a *Api) warnUnusedCredentials(oidcIssuer string) {
	const next = "the next major version of Gotenberg turns it on in that case. Set the flag, or unset the credentials"

	if a.basicAuthUsername == "" && os.Getenv(basicAuthUsernameEnvVar) != "" && os.Getenv(basicAuthPasswordEnvVar) != "" {
		a.logger.WarnContext(context.Background(),
			fmt.Sprintf("%s and %s are set, but %s is not, so basic authentication is off; %s", basicAuthUsernameEnvVar, basicAuthPasswordEnvVar, gotenberg.FlagAndEnvVar("api-enable-basic-auth"), next),
			slog.String("flag", "--api-enable-basic-auth"),
			slog.String("env", "API_ENABLE_BASIC_AUTH"),
		)
	}

	if !a.oidcEnabled && oidcIssuer != "" {
		a.logger.WarnContext(context.Background(),
			fmt.Sprintf("%s is set, but %s is not, so OIDC authentication is off; %s", gotenberg.FlagAndEnvVar("api-oidc-issuer"), gotenberg.FlagAndEnvVar("api-enable-oidc-auth"), next),
			slog.String("flag", "--api-enable-oidc-auth"),
			slog.String("env", "API_ENABLE_OIDC_AUTH"),
		)
	}
}

// Validate validates the module properties.
func (a *Api) Validate() error {
	var err error

	if a.port < 1 || a.port > 65535 {
		err = errors.Join(err,
			fmt.Errorf("invalid port %d: set %s, or the variable %s names, to a number from 1 to 65535", a.port, gotenberg.FlagAndEnvVar("api-port"), gotenberg.FlagAndEnvVar("api-port-from-env")),
		)
	}

	if a.bindIp != "" && net.ParseIP(a.bindIp) == nil {
		err = errors.Join(err, fmt.Errorf("invalid value '%s' for %s: give an IP address such as 127.0.0.1 or ::1", a.bindIp, gotenberg.FlagAndEnvVar("api-bind-ip")))
	}

	if a.timeout <= 0 {
		err = errors.Join(err, fmt.Errorf("invalid value '%s' for %s: give a duration above 0, such as 30s", a.timeout, gotenberg.FlagAndEnvVar("api-timeout")))
	}

	if a.archiveCfg.maxEntries <= 0 {
		err = errors.Join(err,
			fmt.Errorf("archive max entries must be positive, got %d; set --api-archive-max-entries (env API_ARCHIVE_MAX_ENTRIES)", a.archiveCfg.maxEntries),
		)
	}

	if a.archiveCfg.maxRatio <= 0 {
		err = errors.Join(err,
			fmt.Errorf("archive max ratio must be positive, got %d; set --api-archive-max-ratio (env API_ARCHIVE_MAX_RATIO)", a.archiveCfg.maxRatio),
		)
	}

	if (a.tlsCertFile != "" && a.tlsKeyFile == "") || (a.tlsCertFile == "" && a.tlsKeyFile != "") {
		err = errors.Join(err,
			fmt.Errorf("set both %s and %s, or neither", gotenberg.FlagAndEnvVar("api-tls-cert-file"), gotenberg.FlagAndEnvVar("api-tls-key-file")),
		)
	}

	if !strings.HasPrefix(a.rootPath, "/") {
		err = errors.Join(err,
			fmt.Errorf("invalid value '%s' for %s: it must start with /, such as /gotenberg/", a.rootPath, gotenberg.FlagAndEnvVar("api-root-path")),
		)
	}

	if !strings.HasSuffix(a.rootPath, "/") {
		err = errors.Join(err,
			fmt.Errorf("invalid value '%s' for %s: it must end with /, such as /gotenberg/", a.rootPath, gotenberg.FlagAndEnvVar("api-root-path")),
		)
	}

	if len(strings.TrimSpace(a.correlationIdHeader)) == 0 {
		err = errors.Join(err,
			fmt.Errorf("%s must not be empty; give a header name such as Gotenberg-Trace", gotenberg.FlagAndEnvVar("api-correlation-id-header")),
		)
	}

	if a.basicAuthUsername != "" && a.oidcEnabled {
		err = errors.Join(err,
			fmt.Errorf("basic authentication and OIDC authentication cannot both be enabled; unset %s or %s", gotenberg.FlagAndEnvVar("api-enable-basic-auth"), gotenberg.FlagAndEnvVar("api-enable-oidc-auth")),
		)
	}

	if a.oidcEnabled {
		if a.oidcIssuer == "" {
			err = errors.Join(err,
				fmt.Errorf("OIDC issuer must not be empty when OIDC auth is enabled; set %s", gotenberg.FlagAndEnvVar("api-oidc-issuer")),
			)
		}
		if a.oidcAudience == "" {
			err = errors.Join(err,
				fmt.Errorf("OIDC audience must not be empty when OIDC auth is enabled; set %s", gotenberg.FlagAndEnvVar("api-oidc-audience")),
			)
		}
	}

	if err != nil {
		return err
	}

	routesMap := make(map[string]string, len(a.routes)+3)
	routesMap["/health"] = "/health"
	routesMap["/version"] = "/version"
	routesMap["/debug"] = "/debug"

	for _, route := range a.routes {
		if route.Path == "" {
			return errors.New("route with empty path cannot be registered")
		}

		if !strings.HasPrefix(route.Path, "/") {
			return fmt.Errorf("route '%s' does not start with /", route.Path)
		}

		if route.IsMultipart && !strings.HasPrefix(route.Path, "/forms") {
			return fmt.Errorf("multipart/form-data route '%s' does not start with /forms", route.Path)
		}

		if route.Method == "" {
			return fmt.Errorf("route '%s' has an empty method", route.Path)
		}

		if route.Handler == nil {
			return fmt.Errorf("route '%s' has a nil handler", route.Path)
		}

		if _, ok := routesMap[route.Path]; ok {
			return fmt.Errorf("route '%s' is already registered", route.Path)
		}

		routesMap[route.Path] = route.Path
	}

	for _, middleware := range a.externalMiddlewares {
		if middleware.Handler == nil {
			return errors.New("a middleware has a nil handler")
		}
	}

	return nil
}

// newEchoServer builds the [echo.Echo] instance with the settings Gotenberg
// relies on, independently of the routes and middlewares added by [Api.Start].
func newEchoServer() *echo.Echo {
	srv := echo.New()
	srv.HTTPErrorHandler = httpErrorHandler()
	// Echo v5 serves files through Echo.Filesystem, an [fs.FS] rooted at the
	// working directory, and [fs.FS] rejects absolute names. Every output file
	// lives under the request's temporary directory, so Context.Attachment gets
	// an absolute path and the default filesystem answers 404 for every
	// conversion. Rooting at "/" restores the v4 behavior, where the path was
	// opened as-is.
	srv.Filesystem = echo.NewDefaultFS("/")
	// Echo v5 dropped the X-Forwarded-For and X-Real-IP fallbacks from
	// Context.RealIP. Keep the previous behavior so that the access log still
	// reports the client IP when Gotenberg sits behind a reverse proxy.
	srv.IPExtractor = echo.LegacyIPExtractor()

	return srv
}

// spanServerName returns the primary server name of the server spans: the bind
// IP and the port. An empty or unspecified bind IP, such as 0.0.0.0 or ::,
// names no host, so it returns "" and the spans read the request's Host
// instead.
func spanServerName(bindIp string, port int) string {
	ip := net.ParseIP(bindIp)
	if ip == nil || ip.IsUnspecified() {
		return ""
	}

	return net.JoinHostPort(bindIp, strconv.Itoa(port))
}

// Start starts the HTTP server.
func (a *Api) Start() error {
	a.srv = newEchoServer()

	// Let's prepare the modules' routes.
	var disableTelemetryForPaths []string
	for i, route := range a.routes {
		a.routes[i].Path = strings.TrimPrefix(route.Path, "/")

		if route.DisableTelemetry {
			disableTelemetryForPaths = append(disableTelemetryForPaths, strings.TrimPrefix(route.Path, "/"))
		}
	}

	// Check if the user wishes to disable telemetry for specific routes.
	if a.disableHealthCheckRouteTelemetry {
		disableTelemetryForPaths = append(disableTelemetryForPaths, "health")
	}
	if a.disableRootRouteTelemetry {
		disableTelemetryForPaths = append(disableTelemetryForPaths, "")
	}
	if a.disableDebugRouteTelemetry {
		disableTelemetryForPaths = append(disableTelemetryForPaths, "debug")
	}
	if a.disableVersionRouteTelemetry {
		disableTelemetryForPaths = append(disableTelemetryForPaths, "version")
	}

	serverName := spanServerName(a.bindIp, a.port)
	listenAddress := net.JoinHostPort(a.bindIp, strconv.Itoa(a.port))

	// Add the API middlewares.
	a.srv.Pre(
		latencyMiddleware(),
		rootPathMiddleware(a.rootPath),
		outputFilenameMiddleware(),
		telemetryMiddleware(a.logger, serverName, listenAddress, a.correlationIdHeader, disableTelemetryForPaths),
	)

	// Without authentication, the version is public: every answer carries it,
	// the 404 and 405 of the router included. With authentication, only the
	// authenticated routes advertise it.
	if a.basicAuthUsername == "" && !a.oidcEnabled {
		a.srv.Pre(versionHeaderMiddleware())
	}

	// Add the modules' middlewares in their respective stacks.
	var externalMultipartMiddlewares []Middleware
	for _, externalMiddleware := range a.externalMiddlewares {
		switch externalMiddleware.Stack {
		case PreRouterStack:
			a.srv.Pre(externalMiddleware.Handler)
		case MultipartStack:
			externalMultipartMiddlewares = append(externalMultipartMiddlewares, externalMiddleware)
		case DefaultStack:
			a.srv.Use(externalMiddleware.Handler)
		}
	}

	hardTimeout := a.timeout + hardTimeoutDelay

	// Authentication?
	var securityMiddleware echo.MiddlewareFunc
	switch {
	case a.basicAuthUsername != "":
		securityMiddleware = basicAuthMiddleware(a.basicAuthUsername, a.basicAuthPassword)
	case a.oidcEnabled:
		verifier, err := a.buildOidcVerifier()
		if err != nil {
			return fmt.Errorf("build OIDC verifier: %w", err)
		}
		securityMiddleware = oidcAuthMiddleware(verifier)
	default:
		securityMiddleware = func(next echo.HandlerFunc) echo.HandlerFunc {
			return func(c *echo.Context) error {
				return next(c)
			}
		}
	}

	// Only authenticated routes advertise the version, so that enabling
	// authentication also hides it from anonymous clients, as it does for the
	// version route.
	versionHeader := versionHeaderMiddleware()

	// Add the modules' routes and their specific middlewares.
	for _, route := range a.routes {
		var middlewares []echo.MiddlewareFunc
		middlewares = append(middlewares, securityMiddleware, versionHeader)

		if route.IsMultipart {
			if route.AnswersDirectly {
				middlewares = append(middlewares, answersDirectlyMiddleware())
			}

			middlewares = append(middlewares, contextMiddleware(a.fs, a.timeout, a.bodyLimit, a.downloadFromCfg, a.archiveCfg))

			for _, externalMultipartMiddleware := range externalMultipartMiddlewares {
				middlewares = append(middlewares, externalMultipartMiddleware.Handler)
			}

			middlewares = append(middlewares, hardTimeoutMiddleware(a.timeout, hardTimeout))
		}

		a.srv.Add(
			route.Method,
			fmt.Sprintf("%s%s", a.rootPath, route.Path),
			route.Handler,
			middlewares...,
		)
	}

	// Root route.
	a.srv.GET(
		a.rootPath,
		func(c *echo.Context) error {
			return c.HTML(http.StatusOK, `Hey, Gotenberg has no UI, it's an API. Head to the <a href="https://gotenberg.dev">documentation</a> to learn how to interact with it 🚀`)
		},
		securityMiddleware,
		versionHeader,
	)

	// Favicon route.
	a.srv.GET(
		fmt.Sprintf("%s%s", a.rootPath, "favicon.ico"),
		func(c *echo.Context) error {
			return c.NoContent(http.StatusNoContent)
		},
		securityMiddleware,
		versionHeader,
	)

	// Let's not forget the health check routes...
	checks := make([]health.CheckerOption, len(a.healthChecks), len(a.healthChecks)+1)
	copy(checks, a.healthChecks)
	checks = append(checks, health.WithTimeout(a.timeout))
	checker := health.NewChecker(checks...)
	// The health handler writes its own response, so the hard timeout is
	// [http.TimeoutHandler]'s: it buffers what the handler writes and drops it
	// once the time is up, rather than let a late answer reach the response.
	_, hardTimeoutMessage := ParseError(&timeoutError{limit: a.timeout, err: context.DeadlineExceeded})
	healthCheckHandler := echo.WrapHandler(http.TimeoutHandler(health.NewHandler(checker), hardTimeout, hardTimeoutMessage))

	a.srv.GET(fmt.Sprintf("%s%s", a.rootPath, "health"), healthCheckHandler)
	a.srv.HEAD(fmt.Sprintf("%s%s", a.rootPath, "health"), healthCheckHandler)

	// ...the version route.
	a.srv.GET(
		fmt.Sprintf("%s%s", a.rootPath, "version"),
		func(c *echo.Context) error {
			return c.String(http.StatusOK, gotenberg.Version)
		},
		securityMiddleware,
		versionHeader,
	)

	// ...and the debug route.
	if a.enableDebugRoute {
		a.srv.GET(
			fmt.Sprintf("%s%s", a.rootPath, "debug"),
			func(c *echo.Context) error {
				return c.JSONPretty(http.StatusOK, gotenberg.Debug(), "  ")
			},
			securityMiddleware,
			versionHeader,
		)
	}

	// Wait for all modules to be ready.
	ctx, cancel := context.WithTimeout(context.Background(), a.startTimeout)
	defer cancel()

	eg, readyCtx := errgroup.WithContext(ctx)
	for _, f := range a.readyFn {
		eg.Go(func() error {
			return f(readyCtx)
		})
	}

	err := eg.Wait()
	if errors.Is(err, context.DeadlineExceeded) && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("modules not ready within %s, increase the time limit of the engine that is slow to start, %s or %s, and %s if it is set: %w", a.startTimeout, gotenberg.FlagAndEnvVar(chromiumStartTimeoutFlag), gotenberg.FlagAndEnvVar(libreOfficeStartTimeoutFlag), gotenberg.FlagAndEnvVar("api-start-timeout"), err)
	}
	if err != nil {
		return fmt.Errorf("waiting for modules readiness: %w", err)
	}

	// Start returns once the server accepts connections, or failed to.
	ready := make(chan error, 1)
	var listenOnce sync.Once
	// listening reports whether Start gets err, which it then returns.
	listening := func(err error) (first bool) {
		listenOnce.Do(func() {
			ready <- err
			first = true
		})

		return first
	}

	startConfig := echo.StartConfig{
		Address:    listenAddress,
		HideBanner: true,
		HidePort:   true,
		ListenerAddrFunc: func(addr net.Addr) {
			a.listenAddr = addr.String()
			listening(nil)
		},
		// Stop drains the server itself, bounded by the graceful shutdown
		// duration.
		GracefulTimeout: -1,
		BeforeServeFunc: func(s *http.Server) error {
			a.serverMu.Lock()
			defer a.serverMu.Unlock()

			if a.stopping {
				return http.ErrServerClosed
			}
			a.server = s

			s.ReadTimeout = a.timeout
			s.IdleTimeout = a.timeout
			s.WriteTimeout = writeTimeout(a.timeout)

			// Advertise the HTTP/2 default SETTINGS_MAX_FRAME_SIZE (16 KiB)
			// instead of Go's 1 MiB default. Proxies such as Cloud Run's honor
			// the advertised size and send DATA frames of hundreds of KiB on a
			// fast link, while Go's server answers with a WINDOW_UPDATE pair
			// for roughly every 4 KiB it consumes. That volume exceeds the
			// proxy's per-frame WINDOW_UPDATE allowance, so it drops the
			// connection mid-upload and the client sees a 502 "protocol
			// error" or "client disconnected". With 16 KiB frames the ratio
			// stays within limits. See
			// https://github.com/golang/go/issues/73343 and
			// https://github.com/gotenberg/gotenberg/issues/1112.
			s.HTTP2 = &http.HTTP2Config{MaxReadFrameSize: 16 << 10}

			if a.tlsCertFile == "" || a.tlsKeyFile == "" {
				// Serve HTTP/2 Cleartext (h2c). Echo v5 dropped
				// StartH2CServer and golang.org/x/net/http2/h2c is deprecated,
				// so the standard library serves h2c through Server.Protocols
				// instead.
				protocols := new(http.Protocols)
				protocols.SetHTTP1(true)
				protocols.SetUnencryptedHTTP2(true)
				s.Protocols = protocols
			}

			return nil
		},
	}

	// Read the TLS certificate and key here rather than handing their paths
	// to Echo: StartTLS reads string paths through os.DirFS("."), which
	// rejects absolute paths (fs.ErrInvalid), and it does so in the serve
	// goroutine, where an error is only logged. Reading them now accepts any
	// path and fails the startup when a file is missing or unreadable.
	// See https://github.com/gotenberg/gotenberg/issues/1690.
	var tlsCert, tlsKey []byte
	if a.tlsCertFile != "" && a.tlsKeyFile != "" {
		tlsCert, err = os.ReadFile(a.tlsCertFile)
		if err != nil {
			return fmt.Errorf("read TLS certificate file: %w", err)
		}

		tlsKey, err = os.ReadFile(a.tlsKeyFile)
		if err != nil {
			return fmt.Errorf("read TLS key file: %w", err)
		}
	}

	a.serveDone = make(chan struct{})

	// As the following code is blocking, run it in a goroutine.
	go func() {
		defer close(a.serveDone)
		// Serving may end before listening, such as on a port in use: Start
		// then returns its error.
		defer listening(errors.New("server stopped before listening"))

		var err error
		if tlsCert != nil && tlsKey != nil {
			// Start an HTTPS server (supports HTTP/2).
			err = startConfig.StartTLS(context.Background(), a.srv, tlsCert, tlsKey)
		} else {
			// Start an HTTP/2 Cleartext (non-HTTPS) server.
			err = startConfig.Start(context.Background(), a.srv)
		}
		if !listening(err) && err != nil && !errors.Is(err, http.ErrServerClosed) {
			a.logger.ErrorContext(context.Background(), err.Error())
		}
	}()

	err = <-ready
	if errors.Is(err, syscall.EADDRINUSE) {
		return fmt.Errorf("listen on %s: %w; stop the program that uses this port, or set another one with %s", startConfig.Address, err, gotenberg.FlagAndEnvVar("api-port"))
	}
	if err != nil {
		return fmt.Errorf("listen on %s: %w", startConfig.Address, err)
	}

	return nil
}

// Report describes the address the API listens on, and its authentication.
func (a *Api) Report() gotenberg.Report {
	scheme := "http"
	if a.tlsCertFile != "" && a.tlsKeyFile != "" {
		scheme = "https"
	}

	fields := []gotenberg.ReportField{
		{Key: "address", Value: fmt.Sprintf("%s://%s%s", scheme, a.listenAddr, a.rootPath)},
	}

	switch {
	case a.basicAuthUsername != "":
		fields = append(fields, gotenberg.ReportField{Key: "auth", Value: "basic", Text: "basic auth"})
	case a.oidcEnabled:
		fields = append(fields, gotenberg.ReportField{Key: "auth", Value: "oidc", Text: "OIDC auth"})
	}

	return gotenberg.Report{Name: "API", Fields: fields}
}

// shutdown stops accepting requests and waits for the in-flight ones, or for
// ctx to be done, in which case it closes their connections.
func (a *Api) shutdown(ctx context.Context) error {
	a.serverMu.Lock()
	a.stopping = true
	srv := a.server
	a.serverMu.Unlock()

	if srv == nil {
		// Start never served, and never will.
		return nil
	}

	err := srv.Shutdown(ctx)
	if err != nil {
		closeErr := srv.Close()
		return errors.Join(err, closeErr)
	}

	<-a.serveDone

	return nil
}

// Stop stops accepting requests, then waits for the synchronous ones and the
// asynchronous ones, such as webhook deliveries, to complete. The engines
// these requests use stop afterward. See [gotenberg.Ingress].
func (a *Api) Stop(ctx context.Context) error {
	err := a.shutdown(ctx)
	if err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}

	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		var count int64
		for _, asyncCounter := range a.asyncCounters {
			count += asyncCounter.AsyncCount()
		}
		if count == 0 {
			return nil
		}

		select {
		case <-ctx.Done():
			return fmt.Errorf("%d asynchronous requests still running: %w", count, ctx.Err())
		case <-ticker.C:
		}
	}
}

// Ingress marks the API as the [gotenberg.Ingress] of the engines.
func (a *Api) Ingress() {}

// Interface guards.
var (
	_ gotenberg.Module      = (*Api)(nil)
	_ gotenberg.Provisioner = (*Api)(nil)
	_ gotenberg.Validator   = (*Api)(nil)
	_ gotenberg.App         = (*Api)(nil)
	_ gotenberg.Ingress     = (*Api)(nil)
	_ gotenberg.Reporter    = (*Api)(nil)
)

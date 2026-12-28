package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

type libreOffice interface {
	gotenberg.Process
	pdf(ctx context.Context, logger *slog.Logger, inputPath, outputPath string, options Options) (documentPages, error)
	pages(ctx context.Context, logger *slog.Logger, inputPath string, options Options) (documentPages, error)
}

// documentPages describes the pages a PageRanges value numbers: their count,
// 0 when LibreOffice does not tell it, and the 1-based numbers of the hidden
// slides, which the export leaves out unless ExportHiddenSlides.
type documentPages struct {
	count  int
	hidden []int
}

type libreOfficeArguments struct {
	// binPath is the soffice binary. Its directory is the LibreOffice program
	// directory lok loads LibreOffice from.
	binPath      string
	lokBinPath   string
	startTimeout time.Duration
	// maxMemory is the anonymous resident memory, in bytes, lok may hold
	// during a conversion, 0 to guard the container's memory limit instead
	// (see --libreoffice-max-memory).
	maxMemory gotenberg.Limit
	// enableMacros lets lok run the documents' macros. Off by default: a
	// macro runs code inside the container.
	enableMacros bool
	outbound     gotenberg.OutboundPolicy
}

// libreOfficeProcess runs LibreOffice in a long-running lok process, which
// converts the documents it reads as JSON lines on its standard input, one at
// a time, and answers each with a JSON line on its standard output.
type libreOfficeProcess struct {
	userProfileDirPath string
	cmd                *gotenberg.Cmd
	stdin              io.WriteCloser
	stdout             *bufio.Reader
	exited             chan struct{}
	proxy              *libreOfficeProxy
	cfgMu              sync.RWMutex
	convMu             sync.Mutex
	// lifecycleMu serializes Start and Stop. isStarted alone cannot: a start
	// only sets it once lok is ready, so two overlapping starts would each
	// spawn a lok process and leak one.
	lifecycleMu sync.Mutex
	isStarted   atomic.Bool

	arguments libreOfficeArguments
	fs        *gotenberg.FileSystem
}

func newLibreOfficeProcess(arguments libreOfficeArguments) libreOffice {
	p := &libreOfficeProcess{
		arguments: arguments,
		fs:        gotenberg.NewFileSystem(new(gotenberg.OsMkdirAll)),
	}
	p.isStarted.Store(false)

	return p
}

// lokRequest is a conversion request of lok's long-running mode. Every option
// is sent, so lok's own defaults never apply, but the ones the client may leave
// unset: the margins, the fit to pages and the options of the sheets, which then
// stay the document's, and the watermark rotation, whose angle LibreOffice then
// picks.
type lokRequest struct {
	InputPath  string `json:"inputPath"`
	OutputPath string `json:"outputPath"`
	// CountPages asks for the page count without exporting.
	CountPages bool   `json:"countPages,omitempty"`
	Password   string `json:"password,omitempty"` //nolint:gosec // document open password, sent to the local lok process only
	Locale     string `json:"locale,omitempty"`
	// EnableMacros is always sent, so lok's own default never applies. See
	// --libreoffice-enable-macros.
	EnableMacros bool `json:"enableMacros"`
	// HideDocumentFolder is always true: a field that shows the path of the
	// document would show the folder of the request.
	HideDocumentFolder              bool   `json:"hideDocumentFolder"`
	Landscape                       bool   `json:"landscape"`
	PaperFormat                     int    `json:"paperFormat"`
	PaperWidth                      int    `json:"paperWidth"`
	PaperHeight                     int    `json:"paperHeight"`
	KeepPageOrientation             bool   `json:"keepPageOrientation,omitempty"`
	MarginTop                       *int   `json:"marginTop,omitempty"`
	MarginRight                     *int   `json:"marginRight,omitempty"`
	MarginBottom                    *int   `json:"marginBottom,omitempty"`
	MarginLeft                      *int   `json:"marginLeft,omitempty"`
	FitToPagesWide                  *int   `json:"fitToPagesWide,omitempty"`
	FitToPagesTall                  *int   `json:"fitToPagesTall,omitempty"`
	CSVSeparators                   string `json:"csvSeparators,omitempty"`
	CSVAsText                       bool   `json:"csvAsText,omitempty"`
	RepeatRows                      *int   `json:"repeatRows,omitempty"`
	PrintGridlines                  *bool  `json:"printGridlines,omitempty"`
	PrintHeadings                   *bool  `json:"printHeadings,omitempty"`
	Recalculate                     bool   `json:"recalculate,omitempty"`
	PageRanges                      string `json:"pageRanges"`
	UpdateIndexes                   bool   `json:"updateIndexes"`
	DisableCalcHeader               bool   `json:"disableCalcHeader"`
	ExportFormFields                bool   `json:"exportFormFields"`
	AllowDuplicateFieldNames        bool   `json:"allowDuplicateFieldNames"`
	ExportBookmarks                 bool   `json:"exportBookmarks"`
	ExportBookmarksToPdfDestination bool   `json:"exportBookmarksToPdfDestination"`
	ExportPlaceholders              bool   `json:"exportPlaceholders"`
	ExportNotes                     bool   `json:"exportNotes"`
	ExportNotesPages                bool   `json:"exportNotesPages"`
	ExportOnlyNotesPages            bool   `json:"exportOnlyNotesPages"`
	ExportNotesInMargin             bool   `json:"exportNotesInMargin"`
	ShowTrackedChanges              bool   `json:"showTrackedChanges"`
	ConvertOooTargetToPdfTarget     bool   `json:"convertOooTargetToPdfTarget"`
	ExportLinksRelativeFsys         bool   `json:"exportLinksRelativeFsys"`
	ExportHiddenSlides              bool   `json:"exportHiddenSlides"`
	SkipEmptyPages                  bool   `json:"skipEmptyPages"`
	AddOriginalDocumentAsStream     bool   `json:"addOriginalDocumentAsStream"`
	SinglePageSheets                bool   `json:"singlePageSheets"`
	ExportHiddenSheets              bool   `json:"exportHiddenSheets,omitempty"`
	InitialView                     int    `json:"initialView"`
	InitialPage                     int    `json:"initialPage"`
	Magnification                   int    `json:"magnification"`
	Zoom                            int    `json:"zoom"`
	PageLayout                      int    `json:"pageLayout"`
	ResizeWindowToInitialPage       bool   `json:"resizeWindowToInitialPage"`
	CenterWindow                    bool   `json:"centerWindow"`
	OpenInFullScreenMode            bool   `json:"openInFullScreenMode"`
	DisplayPDFDocumentTitle         bool   `json:"displayPDFDocumentTitle"`
	HideViewerMenubar               bool   `json:"hideViewerMenubar"`
	HideViewerToolbar               bool   `json:"hideViewerToolbar"`
	HideViewerWindowControls        bool   `json:"hideViewerWindowControls"`
	UseTransitionEffects            bool   `json:"useTransitionEffects"`
	OpenBookmarkLevels              int    `json:"openBookmarkLevels"`
	LosslessImageCompression        bool   `json:"losslessImageCompression"`
	Quality                         int    `json:"quality"`
	ReduceImageResolution           bool   `json:"reduceImageResolution"`
	MaxImageResolution              int    `json:"maxImageResolution"`
	NativeWatermarkText             string `json:"nativeWatermarkText"`
	NativeWatermarkColor            int    `json:"nativeWatermarkColor"`
	NativeWatermarkFontHeight       int    `json:"nativeWatermarkFontHeight"`
	NativeWatermarkRotateAngle      *int   `json:"nativeWatermarkRotateAngle,omitempty"`
	NativeWatermarkFontName         string `json:"nativeWatermarkFontName"`
	NativeTiledWatermarkText        string `json:"nativeTiledWatermarkText"`
	PdfVersion                      int    `json:"pdfVersion"`
	PdfUniversalAccess              bool   `json:"pdfUniversalAccess"`
	TaggedPdf                       bool   `json:"taggedPdf"`
	EmbedStandardFonts              bool   `json:"embedStandardFonts"`

	Sheets       []string `json:"sheets,omitempty"`
	SheetNumbers []int    `json:"sheetNumbers,omitempty"`
}

// lokResponse is the answer of lok's long-running mode to a request.
type lokResponse struct {
	Success      bool     `json:"success"`
	Code         string   `json:"code"`
	Error        string   `json:"error"`
	FontsMissing []string `json:"fontsMissing"`
	PageCount    int      `json:"pageCount"`
	HiddenSlides []int    `json:"hiddenSlides"`
}

// lok's paper formats: unset keeps the document's size, user takes the width
// and height of the request.
const (
	lokPaperFormatUnset = -1
	lokPaperFormatUser  = 8
)

// pdfVersions maps the native PDF/A formats to lok's SelectPdfVersion values.
var pdfVersions = map[string]int{
	"":     0,
	PdfA1b: 1,
	PdfA2b: 2,
	PdfA3b: 3,
	PdfA4:  4,
}

// Validate returns [ErrInvalidPdfFormats] if lok does not support the PDF/A
// format.
func (f PdfFormats) Validate() error {
	_, ok := pdfVersions[f.PdfA]
	if !ok {
		return ErrInvalidPdfFormats
	}

	return nil
}

// lokMargin converts a margin in inches to the 1/100 mm lok takes, nil when it
// is unset. It caps a margin no page has room for, which lok refuses, as the
// conversion of a float past the integers is undefined.
func lokMargin(inches *float64) *int {
	if inches == nil {
		return nil
	}

	return new(int(math.Min(math.Round(*inches*2540), math.MaxInt32)))
}

// newLokRequest builds the lok request for a conversion.
func newLokRequest(inputPath, outputPath string, options Options) (lokRequest, error) {
	pdfVersion, ok := pdfVersions[options.PdfFormats.PdfA]
	if !ok {
		return lokRequest{}, ErrInvalidPdfFormats
	}

	// LibreOffice's default watermark font. Leaving it out keeps lok's default
	// identical to it.
	fontName := options.NativeWatermarkFontName
	if fontName == "Helvetica" {
		fontName = ""
	}

	// lok's custom paper format takes the size in 1/100 mm; -1 keeps the
	// document's own size.
	paperFormat, paperWidth, paperHeight := lokPaperFormatUnset, 0, 0
	if options.PaperWidth > 0 && options.PaperHeight > 0 {
		paperFormat = lokPaperFormatUser
		paperWidth = int(math.Round(options.PaperWidth * 2540))
		paperHeight = int(math.Round(options.PaperHeight * 2540))
	}

	return lokRequest{
		InputPath:          inputPath,
		OutputPath:         outputPath,
		HideDocumentFolder: true,
		Password:           options.Password,
		Locale:             options.Locale,
		Landscape:          options.Landscape,
		PaperFormat:        paperFormat,
		PaperWidth:         paperWidth,
		PaperHeight:        paperHeight,
		MarginTop:          lokMargin(options.MarginTop),
		MarginRight:        lokMargin(options.MarginRight),
		MarginBottom:       lokMargin(options.MarginBottom),
		MarginLeft:         lokMargin(options.MarginLeft),
		FitToPagesWide:     options.FitToPagesWide,
		FitToPagesTall:     options.FitToPagesTall,
		CSVSeparators:      options.CSVSeparators,
		CSVAsText:          options.CSVAsText,
		RepeatRows:         options.RepeatRows,
		PrintGridlines:     options.PrintGridlines,
		PrintHeadings:      options.PrintHeadings,
		Recalculate:        options.Recalculate,
		PageRanges:         options.PageRanges,
		// See https://github.com/gotenberg/gotenberg/issues/1149.
		UpdateIndexes: options.UpdateIndexes,
		// A CSV becomes a single Calc sheet named after the input file, and
		// Calc's default page style prints that sheet name as a centered
		// header. An upload may keep its UUID-based filename, so the UUID
		// would otherwise leak into the rendered PDF. Spreadsheets that carry
		// their own page styles (XLSX, ODS) are left untouched.
		// See https://github.com/gotenberg/gotenberg/issues/1568.
		DisableCalcHeader:               slices.Contains([]string{".csv", ".tsv"}, strings.ToLower(filepath.Ext(inputPath))),
		ExportFormFields:                options.ExportFormFields,
		AllowDuplicateFieldNames:        options.AllowDuplicateFieldNames,
		ExportBookmarks:                 options.ExportBookmarks,
		ExportBookmarksToPdfDestination: options.ExportBookmarksToPdfDestination,
		ExportPlaceholders:              options.ExportPlaceholders,
		ExportNotes:                     options.ExportNotes,
		ExportNotesPages:                options.ExportNotesPages,
		ExportOnlyNotesPages:            options.ExportOnlyNotesPages,
		ExportNotesInMargin:             options.ExportNotesInMargin,
		ShowTrackedChanges:              options.ShowTrackedChanges,
		ConvertOooTargetToPdfTarget:     options.ConvertOooTargetToPdfTarget,
		ExportLinksRelativeFsys:         options.ExportLinksRelativeFsys,
		ExportHiddenSlides:              options.ExportHiddenSlides,
		SkipEmptyPages:                  options.SkipEmptyPages,
		AddOriginalDocumentAsStream:     options.AddOriginalDocumentAsStream,
		SinglePageSheets:                options.SinglePageSheets,
		Sheets:                          options.Sheets,
		SheetNumbers:                    options.SheetNumbers,
		ExportHiddenSheets:              options.ExportHiddenSheets,
		KeepPageOrientation:             options.KeepPageOrientation,
		InitialView:                     options.InitialView,
		InitialPage:                     options.InitialPage,
		Magnification:                   options.Magnification,
		Zoom:                            options.Zoom,
		PageLayout:                      options.PageLayout,
		ResizeWindowToInitialPage:       options.ResizeWindowToInitialPage,
		CenterWindow:                    options.CenterWindow,
		OpenInFullScreenMode:            options.OpenInFullScreenMode,
		DisplayPDFDocumentTitle:         options.DisplayPDFDocumentTitle,
		HideViewerMenubar:               options.HideViewerMenubar,
		HideViewerToolbar:               options.HideViewerToolbar,
		HideViewerWindowControls:        options.HideViewerWindowControls,
		UseTransitionEffects:            options.UseTransitionEffects,
		OpenBookmarkLevels:              options.OpenBookmarkLevels,
		LosslessImageCompression:        options.LosslessImageCompression,
		Quality:                         options.Quality,
		ReduceImageResolution:           options.ReduceImageResolution,
		MaxImageResolution:              options.MaxImageResolution,
		NativeWatermarkText:             options.NativeWatermarkText,
		NativeWatermarkColor:            options.NativeWatermarkColor,
		NativeWatermarkFontHeight:       options.NativeWatermarkFontHeight,
		NativeWatermarkRotateAngle:      options.NativeWatermarkRotateAngle,
		NativeWatermarkFontName:         fontName,
		NativeTiledWatermarkText:        options.NativeTiledWatermarkText,
		PdfVersion:                      pdfVersion,
		PdfUniversalAccess:              options.PdfFormats.PdfUa,
		TaggedPdf:                       options.GenerateTaggedPdf,
		// PDF/A and PDF/UA require every font embedded.
		EmbedStandardFonts: pdfVersion != 0 || options.PdfFormats.PdfUa,
	}, nil
}

func (p *libreOfficeProcess) Start(ctx context.Context, logger *slog.Logger) error {
	p.lifecycleMu.Lock()
	defer p.lifecycleMu.Unlock()

	err := ctx.Err()
	if err != nil {
		return fmt.Errorf("start LibreOffice: %w", err)
	}

	if p.isStarted.Load() {
		return errors.New("LibreOffice is already started")
	}

	proxy := newLibreOfficeProxy(logger, p.arguments.outbound)
	err = proxy.Start()
	if err != nil {
		return fmt.Errorf("start LibreOffice outbound proxy: %w", err)
	}

	userProfileDirPath := p.fs.NewDirPath()

	var (
		cmd     *gotenberg.Cmd
		stdin   io.WriteCloser
		stdout  *bufio.Reader
		exited  chan struct{}
		success bool
	)

	// Registered here, right after the proxy starts listening, so that every
	// failure below tears it down. A return between the proxy start and this
	// point strands it: its listener stays bound, its Serve goroutine and HTTP
	// client stay alive, and p.proxy is only assigned on success, so nothing
	// could ever reach it to stop it. exec.Cmd.Start fails precisely under fd
	// or memory pressure, and the supervisor retries the launch on the next
	// request, so each stranded proxy compounds the condition that caused it.
	defer func() {
		if success {
			p.cfgMu.Lock()
			defer p.cfgMu.Unlock()

			p.userProfileDirPath = userProfileDirPath
			p.cmd = cmd
			p.stdin = stdin
			p.stdout = stdout
			p.exited = exited
			p.proxy = proxy
			p.isStarted.Store(true)

			return
		}

		// LibreOffice failed to start; tear the proxy down too.
		stopErr := proxy.Stop(context.Background())
		if stopErr != nil {
			logger.WarnContext(context.Background(), fmt.Sprintf("stop LibreOffice outbound proxy after failed start: %s", stopErr))
		}

		// Let's make sure the process is killed. It is nil when the failure
		// happened before the command was built.
		if cmd != nil {
			killErr := cmd.Kill()
			if killErr != nil {
				logger.DebugContext(context.Background(), fmt.Sprintf("kill LibreOffice process: %v", killErr))
			}
		}

		// And the user profile directory is deleted. It may never have been
		// created, which RemoveAll reports as success.
		removeErr := os.RemoveAll(userProfileDirPath)
		if removeErr != nil {
			logger.ErrorContext(context.Background(), fmt.Sprintf("remove LibreOffice's user profile directory: %v", removeErr))

			return
		}

		logger.DebugContext(context.Background(), fmt.Sprintf("'%s' LibreOffice's user profile directory removed", userProfileDirPath))
	}()

	// LibreOffice fetches external content (OOXML images via
	// TargetMode=External, RTF INCLUDEPICTURE, ODT linked images) inside
	// its own libcurl. The profile config routes those fetches through the
	// in-process proxy so the chromium/webhook SSRF filters apply, and
	// blocks content linked from untrusted locations so absolute-path
	// (file://) and direct fetches are dropped at the source. lok loads
	// LibreOffice in its own process, against this profile.
	err = writeProfileConfig(userProfileDirPath, proxy.Addr())
	if err != nil {
		return fmt.Errorf("write LibreOffice profile config: %w", err)
	}

	cmd = gotenberg.Command(
		logger,
		p.arguments.lokBinPath,
		"--long-running",
		"--libreoffice-program-path", filepath.Dir(p.arguments.binPath),
		"--user-profile-path", userProfileDirPath,
	)
	cmd.SetEnv(proxyEnv(os.Environ(), proxy.Addr()))

	in, out, err := cmd.StartWithPipes()
	if err != nil {
		return fmt.Errorf("start lok: %w", err)
	}

	stdin = in
	stdout = bufio.NewReader(out)
	exited = make(chan struct{})

	go func() { //nolint:gosec // G118: the process outlives the start request
		// By waiting the process, we avoid the creation of a zombie process
		// and learn when it exits, which makes it unhealthy.
		waitErr := cmd.Wait()
		if waitErr != nil {
			logger.DebugContext(context.Background(), fmt.Sprintf("lok exited: %s", waitErr))
		}

		close(exited)
	}()

	// lok reads its standard input only once LibreOffice is loaded. A request
	// without paths is answered right away, so its answer tells that the
	// process is ready.
	readyCtx, cancel := context.WithTimeout(ctx, p.arguments.startTimeout)
	defer cancel()

	logger.DebugContext(readyCtx, "waiting for LibreOffice to be loaded...")

	resp, err := exchange(readyCtx, stdin, stdout, exited, struct{}{})
	if err != nil && ctx.Err() != nil {
		// The request gave up first: the start timeout is not to blame.
		return fmt.Errorf("start LibreOffice: %w", err)
	}
	if err != nil && errors.Is(readyCtx.Err(), context.DeadlineExceeded) {
		return &gotenberg.StartTimeoutError{Engine: "libreoffice", Limit: p.arguments.startTimeout, Err: err}
	}
	if err != nil {
		return fmt.Errorf("LibreOffice stopped while starting; set %s to debug to see its output: %w", gotenberg.FlagAndEnvVar("log-level"), err)
	}

	if resp.Code != lokCodeInvalidRequest {
		return fmt.Errorf("unexpected lok answer to the readiness request: %+v", resp)
	}

	logger.DebugContext(readyCtx, "LibreOffice loaded")
	success = true

	return nil
}

func (p *libreOfficeProcess) Stop(logger *slog.Logger) error {
	p.lifecycleMu.Lock()
	defer p.lifecycleMu.Unlock()

	if !p.isStarted.Load() {
		// No big deal? Like calling cancel twice.
		return nil
	}

	// Always remove the user profile directory created for LibreOffice.
	// Gotenberg may exit right after this stop, so it waits for the removal,
	// but not for long: past [profileRemovalWait], the removal goes on alone.
	defer func(userProfileDirPath string, exited <-chan struct{}, stoppedAt time.Time) {
		removed := make(chan struct{})
		go func() {
			defer close(removed)

			// lok may still write to the directory.
			select {
			case <-exited:
			case <-time.After(reapTimeout):
				logger.ErrorContext(context.Background(), "lok not reaped after being killed")
			}

			err := os.RemoveAll(userProfileDirPath)
			if err != nil {
				logger.ErrorContext(context.Background(), fmt.Sprintf("remove LibreOffice's user profile directory: %v", err))
			} else {
				logger.DebugContext(context.Background(), fmt.Sprintf("'%s' LibreOffice's user profile directory removed", userProfileDirPath))
			}

			// Also, remove what LibreOffice leaves in the temporary directory:
			// the single-instance pipe and its own temporary directories.
			err = gotenberg.GarbageCollect(context.Background(), logger, os.TempDir(), []string{"OSL_PIPE_*", "lu*.tmp"}, stoppedAt)
			if err != nil {
				logger.ErrorContext(context.Background(), err.Error())
			}
		}()

		select {
		case <-removed:
		case <-time.After(profileRemovalWait):
			logger.DebugContext(context.Background(), "LibreOffice's user profile directory takes long to remove, do not wait for it")
		}
	}(p.userProfileDirPath, p.exited, time.Now())

	p.cfgMu.Lock()
	defer p.cfgMu.Unlock()

	err := p.cmd.Kill()
	if err != nil {
		return fmt.Errorf("kill lok process: %w", err)
	}

	if p.proxy != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		stopErr := p.proxy.Stop(shutdownCtx)
		cancel()
		if stopErr != nil {
			logger.WarnContext(context.Background(), fmt.Sprintf("stop LibreOffice outbound proxy: %s", stopErr))
		}
		p.proxy = nil
	}

	p.userProfileDirPath = ""
	p.cmd = nil
	p.stdin = nil
	p.stdout = nil
	p.isStarted.Store(false)

	return nil
}

func (p *libreOfficeProcess) Healthy(_ *slog.Logger) bool {
	// Good to know: the supervisor does not call this method if no first start
	// or if the process is restarting.

	if !p.isStarted.Load() {
		return false
	}

	p.cfgMu.RLock()
	defer p.cfgMu.RUnlock()

	select {
	case <-p.exited:
		return false
	default:
		return true
	}
}

func (p *libreOfficeProcess) pdf(ctx context.Context, logger *slog.Logger, inputPath, outputPath string, options Options) (documentPages, error) {
	req, err := newLokRequest(inputPath, outputPath, options)
	if err != nil {
		return documentPages{}, err
	}

	logger.DebugContext(ctx, fmt.Sprintf("print to PDF with: %+v", options))

	resp, err := p.request(ctx, logger, req)
	if err != nil {
		return documentPages{}, err
	}

	pages := documentPages{count: resp.PageCount, hidden: resp.HiddenSlides}
	if len(resp.FontsMissing) == 0 {
		return pages, nil
	}

	if options.FailOnMissingFonts {
		return documentPages{}, &MissingFontsError{Fonts: resp.FontsMissing}
	}

	logger.WarnContext(ctx, fmt.Sprintf("LibreOffice drew these fonts with other fonts, as they are not installed: %s", strings.Join(resp.FontsMissing, ", ")))
	if options.OnWarning != nil {
		options.OnWarning(api.WarningMissingFonts)
	}

	return pages, nil
}

// pages loads and prepares the document as a conversion with options would,
// and returns its pages without exporting it.
func (p *libreOfficeProcess) pages(ctx context.Context, logger *slog.Logger, inputPath string, options Options) (documentPages, error) {
	req, err := newLokRequest(inputPath, "", options)
	if err != nil {
		return documentPages{}, err
	}
	req.CountPages = true

	resp, err := p.request(ctx, logger, req)
	if err != nil {
		return documentPages{}, err
	}

	return documentPages{count: resp.PageCount, hidden: resp.HiddenSlides}, nil
}

// request sends req to lok and returns its successful answer, or the error a
// failed one maps to.
func (p *libreOfficeProcess) request(ctx context.Context, logger *slog.Logger, req lokRequest) (lokResponse, error) {
	if !p.isStarted.Load() {
		return lokResponse{}, errors.New("LibreOffice not started, cannot handle PDF conversion")
	}

	inputPath := req.InputPath
	req.EnableMacros = p.arguments.enableMacros

	// lok converts one document at a time, and a request must read its own
	// answer.
	p.convMu.Lock()
	defer p.convMu.Unlock()

	p.cfgMu.RLock()
	cmd, stdin, stdout, exited, proxy := p.cmd, p.stdin, p.stdout, p.exited, p.proxy
	p.cfgMu.RUnlock()

	// A stop may have run between the isStarted check and the lock.
	if cmd == nil || stdin == nil {
		return lokResponse{}, errors.New("LibreOffice not started, cannot handle PDF conversion")
	}

	// The requests LibreOffice sends meanwhile are this conversion's: the
	// proxy refuses them when the document has no reason to send any, and
	// logs a refusal with the client request's context.
	if proxy != nil {
		detach := proxy.attach(ctx, logger, mayRequest(inputPath, p.arguments.enableMacros))
		defer detach()
	}

	// Sending a request on behalf of a request that gave up would only get
	// lok killed below, for nothing.
	err := ctx.Err()
	if err != nil {
		return lokResponse{}, err
	}

	// A conversion that never stops allocating would get the container
	// OOM-killed, Gotenberg with it: on cgroup v2, Kubernetes kills every
	// process of the container together, and the kernel may pick any process
	// of the container, its first one included. Killing lok first fails this
	// conversion alone. Only a conversion is watched, so that a limit under
	// lok's idle memory fails conversions rather than restarting lok forever.
	// Without --libreoffice-max-memory, the container's own memory limit, if
	// any, is the limit.
	var exceeded atomic.Pointer[string]
	kill := func(detail string) {
		exceeded.Store(&detail)
		logger.WarnContext(ctx, fmt.Sprintf("%s: kill LibreOffice", detail))

		killErr := cmd.Kill()
		if killErr != nil {
			logger.ErrorContext(ctx, fmt.Sprintf("kill lok: %s", killErr))
		}
	}
	watchCtx, cancelWatch := context.WithCancel(ctx)
	watched := make(chan struct{})
	// Waiting for the watch to end means a kill it decided reads as the
	// memory limit, and none lands once this conversion returns.
	stopWatching := func() {
		cancelWatch()
		<-watched
	}
	defer cancelWatch()
	go func() {
		defer close(watched)

		if p.arguments.maxMemory.Value > 0 {
			gotenberg.WatchMemory(watchCtx, logger, cmd.Pid(), uint64(p.arguments.maxMemory.Value), func(used uint64) {
				kill(fmt.Sprintf("LibreOffice holds %s of memory, over the %s of --libreoffice-max-memory (env LIBREOFFICE_MAX_MEMORY)", p.arguments.maxMemory.Format(int64(used)), p.arguments.maxMemory)) //nolint:gosec // a memory fits an int64.
			})

			return
		}

		watchContainerMemory(watchCtx, logger, cmd.Pid(), func(pressure gotenberg.ContainerPressure) {
			kill(fmt.Sprintf("the container holds %s of the %s of memory and swap it may use, LibreOffice %s of it", gotenberg.FormatMemory(pressure.Used), gotenberg.FormatMemory(pressure.Limit), gotenberg.FormatMemory(pressure.Held)))
		})
	}()

	// The kernel may still act first, or LibreOffice fail an allocation and
	// give up on the document: the container's out-of-memory events tell
	// such a failure from a crash, which is retried, or from an unreadable
	// document.
	oomBefore, oomCounted := containerOOMEvents()
	ranOutOfMemory := func() bool {
		oomAfter, ok := containerOOMEvents()
		return oomCounted && ok && oomAfter > oomBefore
	}

	resp, err := exchange(ctx, stdin, stdout, exited, req)
	stopWatching()

	if detail := exceeded.Load(); detail != nil {
		terminate(ctx, logger, cmd, exited)

		return lokResponse{}, &MemoryLimitError{Detail: *detail}
	}

	if err != nil {
		if ctx.Err() != nil {
			// LibreOfficeKit calls cannot be cancelled: kill lok so that its
			// late answer never reaches the next request. Waiting for it to
			// be reaped makes it unhealthy before this task returns, so the
			// supervisor's check after the failed task restarts it right away
			// rather than on the next request.
			// See https://github.com/gotenberg/gotenberg/issues/1726.
			terminate(ctx, logger, cmd, exited)

			return lokResponse{}, ctx.Err()
		}

		if ranOutOfMemory() {
			terminate(ctx, logger, cmd, exited)

			return lokResponse{}, fmt.Errorf("%w: the container ran out of memory, and lok exited: %w", ErrMemoryLimitExceeded, err)
		}

		// lok exited mid-conversion: LibreOffice crashed. The same
		// conversion often succeeds once restarted.
		// See https://github.com/gotenberg/gotenberg/issues/639.
		//
		// The read can fail before the process is reaped, while lok still
		// reports healthy.
		terminate(ctx, logger, cmd, exited)

		return lokResponse{}, fmt.Errorf("%w: %w", ErrCrashed, err)
	}

	// LibreOffice needs no other process between two conversions: one that
	// still runs would last, and hold its memory, until the next restart.
	// See https://github.com/gotenberg/gotenberg/issues/1789.
	if left := cmd.KillDescendants(); left > 0 {
		logger.WarnContext(ctx, fmt.Sprintf("LibreOffice left %d process(es) running after the conversion: killed", left))
	}

	// lok answers once it has trimmed its memory: what it holds now is what
	// the next conversion starts from, which a part of a long document
	// split by pagesPerExport adds to.
	// See https://github.com/gotenberg/gotenberg/issues/1773.
	if logger.Enabled(ctx, slog.LevelDebug) {
		used, memErr := gotenberg.ProcessTreeMemory(cmd.Pid())
		if memErr == nil {
			logger.DebugContext(ctx, fmt.Sprintf("LibreOffice holds %s of memory after the conversion", gotenberg.FormatMemory(used)))
		}
	}

	if resp.Success {
		return resp, nil
	}

	// LibreOffice may survive a failed allocation in a state no later
	// conversion should trust.
	if ranOutOfMemory() {
		terminate(ctx, logger, cmd, exited)

		// Only the detail: the document is not to blame.
		return lokResponse{}, fmt.Errorf("%w: the container ran out of memory: %s", ErrMemoryLimitExceeded, resp.Error)
	}

	if resp.Code == lokCodeOfficeDestroyed || resp.Code == lokCodePanic {
		// lok survived, but its LibreOffice instance is gone or in an unknown
		// state: every later conversion would fail the same way.
		terminate(ctx, logger, cmd, exited)

		return lokResponse{}, fmt.Errorf("%w: %w", ErrCrashed, lokError(resp))
	}

	return lokResponse{}, lokError(resp)
}

// terminate kills lok and waits for it to be reaped, so that the supervisor
// restarts it instead of handing it the next request.
func terminate(ctx context.Context, logger *slog.Logger, cmd *gotenberg.Cmd, exited <-chan struct{}) {
	err := cmd.Kill()
	if err != nil {
		logger.ErrorContext(ctx, fmt.Sprintf("kill lok: %s", err))
	}

	select {
	case <-exited:
	case <-time.After(reapTimeout):
		logger.ErrorContext(ctx, "lok not reaped after being killed")
	}
}

// watchContainerMemory and containerOOMEvents read the container's memory.
// Tests replace them.
var (
	watchContainerMemory = gotenberg.WatchContainerMemory
	containerOOMEvents   = gotenberg.ContainerOOMEvents
)

// reapTimeout bounds the wait for a killed lok process to be reaped.
const reapTimeout = 5 * time.Second

// profileRemovalWait is how long a stop waits for the removal of the user
// profile directory, which takes a few milliseconds on an idle machine.
const profileRemovalWait = 500 * time.Millisecond

// Codes of lok's long-running answers.
const (
	lokCodeInvalidRequest     = "invalid_request"
	lokCodeInvalidPassword    = "invalid_password"
	lokCodeLoadFailed         = "load_failed"
	lokCodeMarginsTooLarge    = "margins_too_large"
	lokCodeRepeatRowsTooLarge = "repeat_rows_too_large"
	lokCodeUnknownSheet       = "unknown_sheet"
	lokCodeSaveFailed         = "save_failed"
	lokCodeOfficeDestroyed    = "office_destroyed"
	lokCodePanic              = "panic"
)

// lokError maps a failed lok answer to the matching sentinel error.
func lokError(resp lokResponse) error {
	detail := errors.New(resp.Error)

	switch resp.Code {
	case lokCodeInvalidPassword:
		return fmt.Errorf("%w: %w", ErrInvalidPassword, detail)
	case lokCodeLoadFailed:
		return fmt.Errorf("%w: %w", ErrLoadFailed, detail)
	case lokCodeMarginsTooLarge:
		return fmt.Errorf("%w: %w", ErrMarginsTooLarge, detail)
	case lokCodeUnknownSheet:
		return &UnknownSheetError{Detail: strings.TrimPrefix(resp.Error, "unknown sheet: ")}
	case lokCodeRepeatRowsTooLarge:
		return fmt.Errorf("%w: %w", ErrRepeatRowsTooLarge, detail)
	case lokCodeSaveFailed:
		return fmt.Errorf("%w: %w", ErrSaveFailed, detail)
	default:
		return fmt.Errorf("lok %s: %w", resp.Code, detail)
	}
}

// exchange writes a request line to lok and reads its answer line. It returns
// early when ctx is done or the process exits, and then leaves the read
// behind: only killing the process ends it.
func exchange(ctx context.Context, stdin io.Writer, stdout *bufio.Reader, exited <-chan struct{}, req any) (lokResponse, error) {
	line, err := json.Marshal(req)
	if err != nil {
		return lokResponse{}, fmt.Errorf("encode lok request: %w", err)
	}

	type result struct {
		resp lokResponse
		err  error
	}

	done := make(chan result, 1)

	go func() {
		_, err := stdin.Write(append(line, '\n'))
		if err != nil {
			done <- result{err: fmt.Errorf("write lok request: %w", err)}
			return
		}

		answer, err := stdout.ReadBytes('\n')
		if err != nil {
			done <- result{err: fmt.Errorf("read lok answer: %w", err)}
			return
		}

		var resp lokResponse
		err = json.Unmarshal(answer, &resp)
		if err != nil {
			done <- result{err: fmt.Errorf("decode lok answer %q: %w", answer, err)}
			return
		}

		done <- result{resp: resp}
	}()

	select {
	case r := <-done:
		return r.resp, r.err
	case <-ctx.Done():
		return lokResponse{}, ctx.Err()
	case <-exited:
		// The answer may have arrived just before the exit.
		select {
		case r := <-done:
			return r.resp, r.err
		default:
			return lokResponse{}, errors.New("lok exited")
		}
	}
}

// Interface guards.
var (
	_ gotenberg.Process = (*libreOfficeProcess)(nil)
	_ libreOffice       = (*libreOfficeProcess)(nil)
)

package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
)

// fakeLokEnv makes the test binary act as lok's long-running mode, so the
// process code runs against the real pipe protocol without LibreOffice.
const fakeLokEnv = "GOTENBERG_TEST_FAKE_LOK"

func TestMain(m *testing.M) {
	if os.Getenv(fakeLokEnv) != "" {
		fakeLok()
		os.Exit(0)
	}

	os.Exit(m.Run())
}

// fakeLok answers each request according to the input filename: "ok" writes
// the output, "fonts" writes it and reports missing fonts, "slides" answers a
// countPages request with four slides, two hidden, "badpass", "unreadable", "destroyed" and "panic" fail with lok's
// codes, "hang" never answers, "hog" allocates until it is killed, and "crash"
// exits. It records its arguments next to its profile.
func fakeLok() {
	for i, arg := range os.Args {
		if arg == "--user-profile-path" && i+1 < len(os.Args) {
			_ = os.WriteFile(filepath.Join(os.Args[i+1], "args"), []byte(strings.Join(os.Args[1:], " ")), 0o600)
		}
	}

	in := bufio.NewReader(os.Stdin)
	out := json.NewEncoder(os.Stdout)

	for {
		line, err := in.ReadBytes('\n')
		if err != nil {
			return
		}

		var req lokRequest
		_ = json.Unmarshal(line, &req)

		name := strings.TrimSuffix(filepath.Base(req.InputPath), filepath.Ext(req.InputPath))
		if req.InputPath == "" {
			name = ""
		}

		switch name {
		case "":
			_ = out.Encode(lokResponse{Code: lokCodeInvalidRequest, Error: "inputPath and outputPath are required"})
		case "ok":
			_ = os.WriteFile(req.OutputPath, line, 0o600)
			_ = out.Encode(lokResponse{Success: true})
		case "slides":
			if !req.CountPages || req.OutputPath != "" {
				_ = out.Encode(lokResponse{Code: lokCodeInvalidRequest, Error: "want a countPages request"})
				continue
			}
			_ = out.Encode(lokResponse{Success: true, PageCount: 4, HiddenSlides: []int{2, 4}})
		case "fonts":
			_ = os.WriteFile(req.OutputPath, line, 0o600)
			_ = out.Encode(lokResponse{Success: true, FontsMissing: []string{"Minion Pro", "Zapfino"}})
		case "badpass":
			_ = out.Encode(lokResponse{Code: lokCodeInvalidPassword, Error: "failed to load document: wrong document password"})
		case "unreadable":
			_ = out.Encode(lokResponse{Code: lokCodeLoadFailed, Error: "failed to load document"})
		case "hang":
			time.Sleep(time.Hour)
		case "crash":
			os.Exit(3)
		case "hog":
			var held [][]byte
			for {
				chunk := make([]byte, 16<<20)
				for i := 0; i < len(chunk); i += 4096 {
					chunk[i] = 1
				}
				held = append(held, chunk)
				time.Sleep(10 * time.Millisecond)
			}
		case "destroyed":
			_ = out.Encode(lokResponse{Code: lokCodeOfficeDestroyed, Error: "office destroyed"})
		case "panic":
			_ = out.Encode(lokResponse{Code: lokCodePanic, Error: "panic during conversion: boom"})
		}
	}
}

func startFakeLok(t *testing.T) *libreOfficeProcess {
	t.Helper()
	t.Setenv(fakeLokEnv, "1")

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	p := newLibreOfficeProcess(libreOfficeArguments{
		binPath:      "/opt/libreoffice/program/soffice.bin",
		lokBinPath:   exe,
		startTimeout: 10 * time.Second,
	}).(*libreOfficeProcess)

	logger := slog.New(slog.DiscardHandler)

	err = p.Start(context.Background(), logger)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	t.Cleanup(func() { _ = p.Stop(logger) })

	return p
}

func TestLibreOfficeProcess(t *testing.T) {
	p := startFakeLok(t)
	logger := slog.New(slog.DiscardHandler)
	dir := t.TempDir()

	args, err := os.ReadFile(filepath.Join(p.userProfileDirPath, "args"))
	if err != nil {
		t.Fatalf("read the fake lok arguments: %v", err)
	}

	want := "--long-running --libreoffice-program-path /opt/libreoffice/program --user-profile-path " + p.userProfileDirPath
	if string(args) != want {
		t.Errorf("lok arguments = %q, want %q", args, want)
	}

	xcu, err := os.ReadFile(filepath.Join(p.userProfileDirPath, "user", "registrymodifications.xcu"))
	if err != nil || !strings.Contains(string(xcu), "BlockUntrustedRefererLinks") {
		t.Errorf("the profile was not seeded before lok started: %v", err)
	}

	output := filepath.Join(dir, "out.pdf")
	options := DefaultOptions()
	options.PdfFormats = PdfFormats{PdfA: PdfA2b}
	options.ShowTrackedChanges = true

	_, err = p.pdf(context.Background(), logger, filepath.Join(dir, "ok.csv"), output, options)
	if err != nil {
		t.Fatalf("pdf: %v", err)
	}

	var sent lokRequest
	data, err := os.ReadFile(output)
	if err != nil || json.Unmarshal(data, &sent) != nil {
		t.Fatalf("the fake lok wrote no request: %v", err)
	}

	if sent.PdfVersion != 2 || !sent.EmbedStandardFonts || !sent.DisableCalcHeader || !sent.UpdateIndexes || !sent.ShowTrackedChanges {
		t.Errorf("request = %+v, want PDF/A-2b with embedded fonts, the CSV header off, indexes updated and tracked changes shown", sent)
	}

	for _, tc := range []struct {
		input string
		want  error
	}{
		{"badpass.docx", ErrInvalidPassword},
		{"unreadable.docx", ErrLoadFailed},
	} {
		_, err = p.pdf(context.Background(), logger, filepath.Join(dir, tc.input), output, DefaultOptions())
		if !errors.Is(err, tc.want) {
			t.Errorf("pdf(%s) = %v, want %v", tc.input, err, tc.want)
		}
	}

	if !p.Healthy(logger) {
		t.Fatal("failed conversions left lok unhealthy")
	}
}

func TestNewLokRequest_Paper(t *testing.T) {
	options := DefaultOptions()

	req, err := newLokRequest("in.docx", "out.pdf", options)
	if err != nil || req.PaperFormat != lokPaperFormatUnset {
		t.Fatalf("no paper size: %+v, %v, want the document's own size", req, err)
	}

	options.PaperWidth, options.PaperHeight = 210/25.4, 297/25.4

	req, err = newLokRequest("in.docx", "out.pdf", options)
	if err != nil || req.PaperFormat != lokPaperFormatUser || req.PaperWidth != 21000 || req.PaperHeight != 29700 {
		t.Fatalf("A4: %+v, %v, want a custom 21000x29700 size", req, err)
	}
}

// The request sends the locale only when the client sets one, so that lok
// keeps the system locale otherwise.
func TestNewLokRequest_Locale(t *testing.T) {
	options := DefaultOptions()

	req, err := newLokRequest("in.xlsx", "out.pdf", options)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	b, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	if strings.Contains(string(b), `"locale"`) {
		t.Fatalf("expected no locale, got %s", b)
	}

	options.Locale = "en-AU"

	req, err = newLokRequest("in.xlsx", "out.pdf", options)
	if err != nil || req.Locale != "en-AU" {
		t.Fatalf("en-AU: %+v, %v, want locale en-AU", req, err)
	}
}

// lok runs macros when enableMacros is true, so the request must say false
// rather than rely on lok's default.
func TestNewLokRequest_DisablesMacrosExplicitly(t *testing.T) {
	req, err := newLokRequest("in.docx", "out.pdf", DefaultOptions())
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	b, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	if !strings.Contains(string(b), `"enableMacros":false`) {
		t.Fatalf("expected an explicit enableMacros:false, got %s", b)
	}
}

// A field that shows the path of the document must not show the folder of the
// request.
func TestNewLokRequest_HidesTheFolder(t *testing.T) {
	req, err := newLokRequest("in.docx", "out.pdf", DefaultOptions())
	if err != nil || !req.HideDocumentFolder {
		t.Fatalf("hideDocumentFolder = %t, %v, want true", req.HideDocumentFolder, err)
	}
}

// The request leaves the watermark rotation out when the client sets none, so
// that LibreOffice picks the angle, and sends any angle set, 0 included.
func TestNewLokRequest_WatermarkRotation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		angle *int
		want  string
	}{
		{name: "unset", angle: nil, want: ""},
		{name: "horizontal", angle: new(0), want: `"nativeWatermarkRotateAngle":0`},
		{name: "45 degrees", angle: new(450), want: `"nativeWatermarkRotateAngle":450`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := DefaultOptions()
			options.NativeWatermarkRotateAngle = tc.angle

			req, err := newLokRequest("in.docx", "out.pdf", options)
			if err != nil {
				t.Fatalf("expected no error, got %v", err)
			}

			b, err := json.Marshal(req)
			if err != nil {
				t.Fatalf("marshal request: %v", err)
			}

			if tc.want == "" {
				if strings.Contains(string(b), "nativeWatermarkRotateAngle") {
					t.Fatalf("expected no nativeWatermarkRotateAngle, got %s", b)
				}
				return
			}

			if !strings.Contains(string(b), tc.want) {
				t.Fatalf("expected %s, got %s", tc.want, b)
			}
		})
	}
}

// The request leaves a margin or a page count out when the client sets none, so
// that the document keeps its own, and sends any set, 0 included.
func TestNewLokRequest_PageSetup(t *testing.T) {
	request := func(options Options) string {
		req, err := newLokRequest("in.docx", "out.pdf", options)
		if err != nil {
			t.Fatalf("expected no error, got %v", err)
		}

		b, err := json.Marshal(req)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}

		return string(b)
	}

	unset := request(DefaultOptions())
	for _, field := range []string{"margin", "fitToPages"} {
		if strings.Contains(unset, field) {
			t.Errorf("expected no %s, got %s", field, unset)
		}
	}

	options := DefaultOptions()
	options.MarginTop, options.MarginRight, options.MarginBottom, options.MarginLeft = new(0.0), new(0.5), new(10/25.4), new(math.MaxFloat64)
	options.FitToPagesWide, options.FitToPagesTall = new(1), new(2)

	want := `"marginTop":0,"marginRight":1270,"marginBottom":1000,"marginLeft":2147483647,"fitToPagesWide":1,"fitToPagesTall":2`
	if got := request(options); !strings.Contains(got, want) {
		t.Errorf("expected %s, got %s", want, got)
	}
}

// A request that selects no sheet and keeps no orientation reads as before.
func TestNewLokRequest_Sheets(t *testing.T) {
	request := func(options Options) string {
		req, err := newLokRequest("in.xlsx", "out.pdf", options)
		if err != nil {
			t.Fatalf("expected no error, got %v", err)
		}

		b, err := json.Marshal(req)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}

		return string(b)
	}

	unset := request(DefaultOptions())
	for _, field := range []string{"sheets", "sheetNumbers", "exportHiddenSheets", "keepPageOrientation"} {
		if strings.Contains(unset, field+`"`) {
			t.Errorf("expected no %s, got %s", field, unset)
		}
	}

	options := DefaultOptions()
	options.Sheets, options.SheetNumbers = []string{"Budget", "2026"}, []int{3}
	options.ExportHiddenSheets, options.KeepPageOrientation = true, true

	got := request(options)
	for _, want := range []string{`"sheets":["Budget","2026"]`, `"sheetNumbers":[3]`, `"exportHiddenSheets":true`, `"keepPageOrientation":true`} {
		if !strings.Contains(got, want) {
			t.Errorf("expected %s, got %s", want, got)
		}
	}
}

func TestLokError_UnknownSheet(t *testing.T) {
	err := lokError(lokResponse{Code: "unknown_sheet", Error: `unknown sheet: the workbook has no sheet named "Nope"`})

	var unknown *UnknownSheetError
	if !errors.As(err, &unknown) || !errors.Is(err, ErrUnknownSheet) {
		t.Fatalf("lokError() = %v, want %v", err, ErrUnknownSheet)
	}
	if want := `the workbook has no sheet named "Nope"`; unknown.Detail != want {
		t.Errorf("detail = %q, want %q", unknown.Detail, want)
	}
}

// The request leaves a sheet option out when the client sets none, so that the
// workbook keeps its own, and sends any set, false included.
func TestNewLokRequest_SheetSetup(t *testing.T) {
	request := func(options Options) string {
		req, err := newLokRequest("in.xlsx", "out.pdf", options)
		if err != nil {
			t.Fatalf("expected no error, got %v", err)
		}

		b, err := json.Marshal(req)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}

		return string(b)
	}

	unset := request(DefaultOptions())
	for _, field := range []string{"csv", "repeatRows", "printGridlines", "printHeadings", "recalculate"} {
		if strings.Contains(unset, field) {
			t.Errorf("expected no %s, got %s", field, unset)
		}
	}

	options := DefaultOptions()
	options.CSVSeparators, options.CSVAsText, options.Recalculate = ";", true, true
	options.RepeatRows, options.PrintGridlines, options.PrintHeadings = new(2), new(false), new(true)

	want := `"csvSeparators":";","csvAsText":true,"repeatRows":2,"printGridlines":false,"printHeadings":true,"recalculate":true`
	if got := request(options); !strings.Contains(got, want) {
		t.Errorf("expected %s, got %s", want, got)
	}
}

// LibreOffice names the sheet of a delimited file after the upload's internal
// filename, which must not print.
func TestNewLokRequest_DisableCalcHeader(t *testing.T) {
	for name, want := range map[string]bool{"a.csv": true, "a.CSV": true, "a.tsv": true, "a.xlsx": false, "a.txt": false} {
		req, err := newLokRequest(name, "out.pdf", DefaultOptions())
		if err != nil {
			t.Fatalf("expected no error, got %v", err)
		}

		if req.DisableCalcHeader != want {
			t.Errorf("DisableCalcHeader of %s = %t, want %t", name, req.DisableCalcHeader, want)
		}
	}
}

func TestLokError_TooLarge(t *testing.T) {
	for code, want := range map[string]error{"margins_too_large": ErrMarginsTooLarge, "repeat_rows_too_large": ErrRepeatRowsTooLarge} {
		if err := lokError(lokResponse{Code: code, Error: "a page keeps 0 mm down"}); !errors.Is(err, want) {
			t.Errorf("lokError(%s) = %v, want %v", code, err, want)
		}
	}
}

// A lok that answers office_destroyed or panic is still running, but unusable:
// the conversion must be retried on a restarted lok.
func TestLibreOfficeProcess_UnusableLokIsTerminated(t *testing.T) {
	for _, input := range []string{"destroyed.docx", "panic.docx"} {
		t.Run(input, func(t *testing.T) {
			p := startFakeLok(t)
			logger := slog.New(slog.DiscardHandler)
			dir := t.TempDir()

			_, err := p.pdf(context.Background(), logger, filepath.Join(dir, input), filepath.Join(dir, "out.pdf"), DefaultOptions())
			if !errors.Is(err, ErrCrashed) {
				t.Fatalf("pdf(%s) = %v, want %v", input, err, ErrCrashed)
			}

			if p.Healthy(logger) {
				t.Fatal("lok still reported healthy, so the supervisor would not restart it")
			}
		})
	}
}

// --libreoffice-enable-macros reaches lok on every request, in both states.
func TestLibreOfficeProcess_EnableMacros(t *testing.T) {
	for _, enableMacros := range []bool{false, true} {
		t.Run(fmt.Sprint(enableMacros), func(t *testing.T) {
			p := startFakeLok(t)
			p.arguments.enableMacros = enableMacros
			dir := t.TempDir()
			output := filepath.Join(dir, "out.pdf")

			_, err := p.pdf(context.Background(), slog.New(slog.DiscardHandler), filepath.Join(dir, "ok.docx"), output, DefaultOptions())
			if err != nil {
				t.Fatalf("pdf: %v", err)
			}

			var sent lokRequest
			data, err := os.ReadFile(output)
			if err != nil || json.Unmarshal(data, &sent) != nil {
				t.Fatalf("the fake lok wrote no request: %v", err)
			}
			if sent.EnableMacros != enableMacros {
				t.Errorf("enableMacros = %t, want %t", sent.EnableMacros, enableMacros)
			}
		})
	}
}

// Missing fonts only log a warning, unless FailOnMissingFonts turns them into
// a MissingFontsError.
func TestLibreOfficeProcess_MissingFonts(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint(fail), func(t *testing.T) {
			p := startFakeLok(t)
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, nil))
			dir := t.TempDir()

			options := DefaultOptions()
			options.FailOnMissingFonts = fail

			_, err := p.pdf(context.Background(), logger, filepath.Join(dir, "fonts.docx"), filepath.Join(dir, "out.pdf"), options)

			var missing *MissingFontsError
			if fail {
				if !errors.As(err, &missing) || !slices.Equal(missing.Fonts, []string{"Minion Pro", "Zapfino"}) {
					t.Fatalf("pdf = %v, want a MissingFontsError listing Minion Pro and Zapfino", err)
				}

				return
			}

			if err != nil {
				t.Fatalf("pdf: %v", err)
			}

			if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), "Minion Pro, Zapfino") {
				t.Errorf("no warning naming the missing fonts:\n%s", logs.String())
			}
		})
	}
}

// pages sends a countPages request and reads the page fields of the answer,
// or the error a failure maps to.
func TestLibreOfficeProcess_Pages(t *testing.T) {
	p := startFakeLok(t)
	logger := slog.New(slog.DiscardHandler)
	dir := t.TempDir()

	got, err := p.pages(context.Background(), logger, filepath.Join(dir, "slides.odp"), DefaultOptions())
	if err != nil {
		t.Fatalf("pages: %v", err)
	}
	if got.count != 4 || !slices.Equal(got.hidden, []int{2, 4}) {
		t.Errorf("pages = %+v, want 4 pages, 2 and 4 hidden", got)
	}

	_, err = p.pages(context.Background(), logger, filepath.Join(dir, "badpass.docx"), DefaultOptions())
	if !errors.Is(err, ErrInvalidPassword) {
		t.Errorf("pages = %v, want %v", err, ErrInvalidPassword)
	}
}

func TestLibreOfficeProcess_InvalidPdfFormats(t *testing.T) {
	p := startFakeLok(t)

	options := DefaultOptions()
	options.PdfFormats = PdfFormats{PdfA: "PDF/A-1a"}

	_, err := p.pdf(context.Background(), slog.New(slog.DiscardHandler), "ok.docx", "out.pdf", options)
	if !errors.Is(err, ErrInvalidPdfFormats) {
		t.Fatalf("pdf = %v, want ErrInvalidPdfFormats", err)
	}
}

// TestLibreOfficeProcess_TimeoutKills pins that a cancelled conversion kills
// lok, so that its late answer can never reach the next request.
func TestLibreOfficeProcess_TimeoutKills(t *testing.T) {
	p := startFakeLok(t)
	logger := slog.New(slog.DiscardHandler)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	_, err := p.pdf(ctx, logger, "hang.docx", "out.pdf", DefaultOptions())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("pdf = %v, want DeadlineExceeded", err)
	}

	select {
	case <-p.exited:
	case <-time.After(5 * time.Second):
		t.Fatal("lok still runs after a cancelled conversion")
	}

	if p.Healthy(logger) {
		t.Fatal("a killed lok reports healthy")
	}
}

func TestLibreOfficeProcess_Crash(t *testing.T) {
	p := startFakeLok(t)
	logger := slog.New(slog.DiscardHandler)

	_, err := p.pdf(context.Background(), logger, "crash.docx", "out.pdf", DefaultOptions())
	if !errors.Is(err, ErrCrashed) {
		t.Fatalf("pdf = %v, want ErrCrashed", err)
	}

	if p.Healthy(logger) {
		t.Fatal("a crashed lok reports healthy")
	}
}

func TestLibreOfficeProcess_MemoryLimit(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the memory limit reads /proc")
	}

	p := startFakeLok(t)
	p.arguments.maxMemory = gotenberg.NewLimit(gotenberg.SizeLimit, 64<<20)
	logger := slog.New(slog.DiscardHandler)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	_, err := p.pdf(ctx, logger, "hog.docx", "out.pdf", DefaultOptions())
	if !errors.Is(err, ErrMemoryLimitExceeded) {
		t.Fatalf("pdf = %v, want ErrMemoryLimitExceeded", err)
	}

	if errors.Is(err, ErrCrashed) {
		t.Fatal("a conversion over the memory limit reads as a crash, which the API retries")
	}

	if p.Healthy(logger) {
		t.Fatal("a lok killed for its memory reports healthy")
	}

	if got := libreofficeErrorType(err); got != "libreoffice_memory_limit" {
		t.Errorf("error type = %q, want libreoffice_memory_limit", got)
	}
}

// A lok whose idle memory is over the limit is not killed between
// conversions: only a conversion is watched.
func TestLibreOfficeProcess_MemoryLimitWatchesConversionsOnly(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the memory limit reads /proc")
	}

	p := startFakeLok(t)
	p.arguments.maxMemory = gotenberg.NewLimit(gotenberg.SizeLimit, 1)
	logger := slog.New(slog.DiscardHandler)

	time.Sleep(5 * gotenberg.MemoryWatchInterval)

	if !p.Healthy(logger) {
		t.Fatal("an idle lok was killed")
	}
}

// fakeOOMEvents makes the container's out-of-memory counter go up after the
// first read, as when the container runs out of memory during a conversion.
func fakeOOMEvents(t *testing.T) {
	t.Helper()

	var reads atomic.Int64
	previous := containerOOMEvents
	containerOOMEvents = func() (uint64, bool) {
		if reads.Add(1) == 1 {
			return 0, true
		}
		return 1, true
	}
	t.Cleanup(func() { containerOOMEvents = previous })
}

// A lok the kernel kills for the container's memory is not a crash: a retry
// would run out again.
func TestLibreOfficeProcess_OutOfMemoryKill(t *testing.T) {
	fakeOOMEvents(t)
	p := startFakeLok(t)
	logger := slog.New(slog.DiscardHandler)

	_, err := p.pdf(context.Background(), logger, "crash.docx", "out.pdf", DefaultOptions())
	if !errors.Is(err, ErrMemoryLimitExceeded) || errors.Is(err, ErrCrashed) {
		t.Fatalf("pdf = %v, want ErrMemoryLimitExceeded and not ErrCrashed", err)
	}

	if p.Healthy(logger) {
		t.Fatal("a lok killed for the container's memory reports healthy")
	}
}

// A document LibreOffice gives up on while the container runs out of memory
// is not unreadable, and LibreOffice is not trusted with the next one.
func TestLibreOfficeProcess_OutOfMemoryLoadFailure(t *testing.T) {
	fakeOOMEvents(t)
	p := startFakeLok(t)
	logger := slog.New(slog.DiscardHandler)

	_, err := p.pdf(context.Background(), logger, "unreadable.docx", "out.pdf", DefaultOptions())
	if !errors.Is(err, ErrMemoryLimitExceeded) || errors.Is(err, ErrLoadFailed) {
		t.Fatalf("pdf = %v, want ErrMemoryLimitExceeded and not ErrLoadFailed", err)
	}

	if p.Healthy(logger) {
		t.Fatal("a lok that ran out of memory reports healthy")
	}
}

// Without --libreoffice-max-memory, the container's memory limit guards the
// conversion; with it, the flag does.
func TestLibreOfficeProcess_ContainerMemoryGuard(t *testing.T) {
	var guarded atomic.Bool
	previous := watchContainerMemory
	watchContainerMemory = func(ctx context.Context, _ *slog.Logger, _ int, exceeded func(gotenberg.ContainerPressure)) {
		guarded.Store(true)
		exceeded(gotenberg.ContainerPressure{Held: 1800 << 20, Used: 1950 << 20, Limit: 2 << 30})
	}
	t.Cleanup(func() { watchContainerMemory = previous })

	logger := slog.New(slog.DiscardHandler)

	t.Run("no flag", func(t *testing.T) {
		guarded.Store(false)
		p := startFakeLok(t)

		_, err := p.pdf(context.Background(), logger, "hang.docx", "out.pdf", DefaultOptions())
		if !errors.Is(err, ErrMemoryLimitExceeded) {
			t.Fatalf("pdf = %v, want ErrMemoryLimitExceeded", err)
		}

		if want := "the container holds 1950 MiB of the 2048 MiB of memory and swap it may use, LibreOffice 1800 MiB of it"; !strings.Contains(err.Error(), want) {
			t.Errorf("pdf = %v, want it to say %q", err, want)
		}

		if p.Healthy(logger) {
			t.Fatal("a lok killed for the container's memory reports healthy")
		}
	})

	t.Run("flag", func(t *testing.T) {
		guarded.Store(false)
		p := startFakeLok(t)
		p.arguments.maxMemory = gotenberg.NewLimit(gotenberg.SizeLimit, 1<<40)

		_, err := p.pdf(context.Background(), logger, "ok.docx", t.TempDir()+"/out.pdf", DefaultOptions())
		if err != nil {
			t.Fatalf("pdf = %v", err)
		}

		if guarded.Load() {
			t.Error("the container's memory limit was watched despite --libreoffice-max-memory")
		}
	})
}

// Gotenberg may exit right after a stop: the user profile directory must be gone
// by then.
func TestLibreOfficeProcess_StopRemovesProfile(t *testing.T) {
	p := startFakeLok(t)
	profile := p.userProfileDirPath

	// Enough files for the removal to outlast a stop that does not wait.
	for i := range 2000 {
		err := os.WriteFile(filepath.Join(profile, fmt.Sprintf("%d", i)), nil, 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}

	err := p.Stop(slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}

	_, err = os.Stat(profile)
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the user profile directory is still there: stat = %v", err)
	}
}

// A failed exec of lok during Start must return an error without panicking and
// remove the user profile directory it created.
func TestLibreOfficeProcess_StartFailureCleansUp(t *testing.T) {
	p := newLibreOfficeProcess(libreOfficeArguments{
		binPath:      "/opt/libreoffice/program/soffice.bin",
		lokBinPath:   filepath.Join(t.TempDir(), "missing-lok"),
		startTimeout: 5 * time.Second,
	}).(*libreOfficeProcess)

	t.Cleanup(func() { _ = os.RemoveAll(p.fs.WorkingDirPath()) })

	logger := slog.New(slog.DiscardHandler)

	err := p.Start(context.Background(), logger)
	if err == nil {
		t.Fatal("expected Start to fail for missing lok binary")
	}

	if p.Healthy(logger) {
		t.Fatal("failed Start left lok healthy")
	}

	entries, err := os.ReadDir(p.fs.WorkingDirPath())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read working directory: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("profile directory left behind after failed Start: %v", entries)
	}
}

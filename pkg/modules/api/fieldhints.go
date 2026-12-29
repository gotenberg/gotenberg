package api

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
)

// shortField is the length under which a form field is only taken for a typo
// of another at one edit.
const shortField = 6

// engineFields lists the form fields a single engine's routes take, by what
// the message of [FormData.RejectUnknown] says of them.
var engineFields = map[string][]string{
	"only /forms/libreoffice/convert takes it": {
		"addOriginalDocumentAsStream", "allowDuplicateFieldNames", "centerWindow", "convertOooTargetToPdfTarget",
		"displayPDFDocumentTitle", "downscaleImagesTo", "exportBookmarksToPdfDestination", "exportLinksRelativeFsys",
		"exportPlaceholders", "hideViewerMenubar", "hideViewerToolbar",
		"hideViewerWindowControls", "initialPage", "initialView", "magnification", "nativeLosslessImageCompression",
		"nativeMaxImageResolution", "nativePdfa", "nativePdfua", "nativeQuality", "nativeReduceImageResolution",
		"nativeTiledWatermarkText", "nativeWatermarkColor", "nativeWatermarkFont", "nativeWatermarkFontSize",
		"nativeWatermarkRotation", "nativeWatermarkText", "openBookmarkLevels", "openInFullScreenMode", "pageLayout",
		"pagesPerExport", "resizeWindowToInitialPage", "useTransitionEffects", "zoom",
	},
	"only the /forms/chromium routes take it": {
		"failOnConsoleExceptions", "failOnConsoleMessageTypes", "failOnHttpStatusCodes", "failOnResourceHttpStatusCodes",
		"deviceScaleFactor", "failOnMissingFonts", "ignoreResourceHttpStatusDomains",
		"ignoreResourceLoadingFailedDomains", "omitBackground", "skipNetworkAlmostIdleEvent", "skipNetworkIdleEvent",
		"timezone", "waitDelay", "waitForExpression", "waitForSelector",
		"waitForWindowStatus",
	},
	"only the /forms/chromium/screenshot routes take it": {
		"clip", "optimizeForSpeed", "selector",
	},
	"only /forms/convert and /forms/libreoffice/convert take it": {
		"csvDetectTypes", "csvSeparators", "exportHiddenSheets", "exportNotes", "exportNotesInMargin", "printGridlines",
		"printHeadings", "recalculate", "repeatRows", "sheets",
	},
	"only /forms/convert takes it": {
		"emailAttachments", "slidesPerPage",
	},
	"only /forms/convert/html and /forms/convert/markdown take it": {
		"firstPageNumber", "footerPages", "headerPages",
	},
}

// unknownFieldHint returns how to fix a value field the route does not read,
// or "" when nothing tells what the client meant.
func (form *FormData) unknownFieldHint(field string) string {
	if field == "files" {
		return "send it as a file, with a filename"
	}

	known := form.fields.names()

	// The native fields of the engines and those of the other routes differ
	// by their prefix alone.
	if name, ok := strings.CutPrefix(field, "native"); ok && name != "" {
		name = strings.ToLower(name[:1]) + name[1:]
		if slices.Contains(known, name) {
			return fmt.Sprintf("this route takes '%s'", name)
		}
	} else if field != "" {
		name = "native" + strings.ToUpper(field[:1]) + field[1:]
		if slices.Contains(known, name) {
			return fmt.Sprintf("this route takes '%s'", name)
		}
	}

	for _, hint := range slices.Sorted(maps.Keys(engineFields)) {
		if slices.Contains(engineFields[hint], field) {
			return hint
		}
	}

	if name := gotenberg.Closest(field, known, shortField); name != "" {
		return fmt.Sprintf("did you mean '%s'?", name)
	}

	return ""
}

// maxFilesInMessage caps the files a message names.
const maxFilesInMessage = 5

// receivedFiles says which files the request holds, for the message of a
// missing one: "; the request has 'a.txt' and 'b.txt'".
func (form *FormData) receivedFiles() string {
	names := slices.Sorted(maps.Keys(form.files))
	if len(names) == 0 {
		return "; the request has no file"
	}

	quoted := make([]string, 0, maxFilesInMessage)
	for _, name := range names[:min(len(names), maxFilesInMessage)] {
		quoted = append(quoted, "'"+name+"'")
	}

	list := strings.Join(quoted, ", ")
	if more := len(names) - len(quoted); more > 0 {
		list += fmt.Sprintf(" and %d more", more)
	}

	message := "; the request has " + list
	if slices.ContainsFunc(names, func(name string) bool { return strings.EqualFold(filepath.Ext(name), ".zip") }) {
		message += fmt.Sprintf("; send a zip archive in the '%s' form field to unpack it", ArchivesFormField)
	}

	return message
}

package chromium

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/chromedp/chromedp"
)

// missingFontsError is a page set in fonts that are neither installed nor
// loaded, when the client asked for none, see [Options.FailOnMissingFonts].
type missingFontsError struct {
	fonts []string
}

// Error implements the error interface.
func (e *missingFontsError) Error() string {
	return "missing fonts: " + strings.Join(e.fonts, ", ")
}

// message returns the client message of the refusal.
func (e *missingFontsError) message() string {
	return fmt.Sprintf("The page uses fonts that are not installed: %s. Install them on the server, load them with the page, or remove the 'failOnMissingFonts' form field to convert with replacement fonts.", strings.Join(e.fonts, ", "))
}

// failOnMissingFontsActionFunc fails with a [missingFontsError] if the page
// draws text in fonts Chromium lacks. It asks the page itself, by measuring
// text: the DevTools command that names the fonts of a node needs domains
// [disableUnusedDomains] turns off. It runs once the page is printed or
// captured, which waits for the fonts of the page: before, one that only the
// print uses has yet to load.
func failOnMissingFontsActionFunc(logger *slog.Logger, fail bool) chromedp.ActionFunc {
	return func(ctx context.Context) error {
		if !fail {
			logger.DebugContext(ctx, "missing fonts not looked for")
			return nil
		}

		var fonts []string
		err := evaluateApart(ctx, missingFontsScript, &fonts)
		if err != nil {
			return fmt.Errorf("look for missing fonts: %w", err)
		}
		if len(fonts) > 0 {
			return &missingFontsError{fonts: fonts}
		}

		return nil
	}
}

// emulatePrintForFontsActionFunc makes a page whose fonts are looked for use
// the media it prints with, as its stylesheet may set other fonts for print.
func emulatePrintForFontsActionFunc(options PdfOptions) chromedp.ActionFunc {
	return func(ctx context.Context) error {
		if !options.FailOnMissingFonts {
			return nil
		}

		return emulatePrint(ctx, options)
	}
}

// missingFontsScript returns, sorted, the first family of each font-family list
// that text of the page is drawn with and that names no available family:
// neither one the page loaded nor one Chromium finds. Chromium finds Arial where
// a font of the same widths replaces it. A generic family, such as sans-serif,
// ends the list: nearly every list has one, so it does not make up for the
// families before it. The names that stand for the font of another system count
// for nothing.
//
// Text in a family that is missing has the width of the family that follows,
// so a family is there if its text differs from the one of either of two
// fallbacks. The text of the page is measured too, for a font without letters,
// such as one of icons.
const missingFontsScript = `(() => {
	const generic = /^(serif|sans-serif|monospace|cursive|fantasy|system-ui|ui-serif|ui-sans-serif|ui-monospace|ui-rounded|math|emoji|fangsong|-webkit-body|-webkit-standard)$/i;
	const elsewhere = /^(-apple-system|blinkmacsystemfont)$/i;
	const unquoted = (family) => family.replace(/^(["'])(.*)\1$/s, "$2").replace(/\\(.)/gs, "$1");

	const loaded = new Set();
	for (const face of document.fonts) {
		if (face.status === "loaded") {
			loaded.add(unquoted(face.family).toLowerCase());
		}
	}

	const canvas = document.createElement("canvas").getContext("2d");
	const width = (families, text) => {
		canvas.font = "72px " + families;
		return canvas.measureText(text).width;
	};
	const isThere = (family, sample) => ["mmmMMMiiillWW@#0", "\u{1F600}\u2713", sample].some((text) =>
		["monospace", "serif"].some((fallback) => width(family + ", " + fallback, text) !== width(fallback, text)));

	const known = new Map();
	const missingOf = (list, sample) => {
		const families = (list.match(/"(?:[^"\\]|\\.)*"|[^,]+/gs) ?? []).map((family) => family.trim()).filter(Boolean);
		let missing = "";
		for (const family of families) {
			if (elsewhere.test(family)) {
				continue;
			}
			if (generic.test(family)) {
				break;
			}
			if (loaded.has(unquoted(family).toLowerCase()) || isThere(family, sample)) {
				return "";
			}
			missing ||= unquoted(family).slice(0, 256);
		}
		return missing;
	};

	const missing = new Set();
	const visit = (root) => {
		const nodes = Document.prototype.createTreeWalker.call(document, root, NodeFilter.SHOW_ELEMENT | NodeFilter.SHOW_TEXT);
		for (let node = nodes.nextNode(); node; node = nodes.nextNode()) {
			if (node.nodeType === Node.ELEMENT_NODE) {
				if (node.shadowRoot) {
					visit(node.shadowRoot);
				}
				continue;
			}
			const element = node.parentElement;
			if (!element || !/\S/.test(node.data)) {
				continue;
			}
			const list = getComputedStyle(element).fontFamily;
			if (!known.has(list)) {
				known.set(list, missingOf(list, node.data.trim().slice(0, 32)));
			}
			const family = known.get(list);
			if (family && !missing.has(family) && element.getClientRects().length) {
				missing.add(family);
			}
		}
	};
	visit(document);

	return [...missing].sort().slice(0, 256);
})()`

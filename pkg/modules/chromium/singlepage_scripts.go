package chromium

// removePageBreaksScript removes the page breaks of the document. Column
// breaks stay. It returns whether the stylesheets may hold @page rules: a
// script cannot read the ones from another origin. It also notes the elements
// [removePageNamesScript] changes.
const removePageBreaksScript = `(() => {
	const harmless = new Set(["", "auto", "avoid", "avoid-page", "avoid-column", "column"]);
	const named = window[Symbol.for("gotenberg-page-names")] = [];
	const removeFrom = (root, elements) => {
		for (const element of elements.call(root, "*")) {
			const style = getComputedStyle(element);
			for (const property of ["break-before", "break-after"]) {
				if (!harmless.has(style.getPropertyValue(property))) {
					element.style?.setProperty(property, "auto", "important");
				}
			}
			if (style.page && style.page !== "auto") {
				named.push(element);
			}
			if (element.shadowRoot) {
				removeFrom(element.shadowRoot, DocumentFragment.prototype.querySelectorAll);
			}
		}
	};
	removeFrom(document, Document.prototype.querySelectorAll);

	const sheet = new CSSStyleSheet();
	sheet.replaceSync("*::before, *::after { break-before: auto !important; break-after: auto !important; }");
	document.adoptedStyleSheets = [...document.adoptedStyleSheets, sheet];

	const mayHoldPageRules = (rules) => {
		for (const rule of rules) {
			if (rule instanceof CSSPageRule) {
				return true;
			}
			try {
				const nested = rule instanceof CSSImportRule ? rule.styleSheet?.cssRules : rule.cssRules;
				if (nested && !(rule instanceof CSSStyleRule) && mayHoldPageRules(nested)) {
					return true;
				}
			} catch {
				return true;
			}
		}
		return false;
	};

	return [...document.styleSheets, ...document.adoptedStyleSheets].some((sheet) => {
		try {
			return mayHoldPageRules(sheet.cssRules);
		} catch {
			return true;
		}
	});
})()`

// removePageNamesScript removes the names elements give to their page, whose
// changes are page breaks too. The name of the first page gives it its size
// and its margins, so it must stay until they are known.
const removePageNamesScript = `(() => {
	const key = Symbol.for("gotenberg-page-names");
	for (const element of window[key]) {
		element.style?.setProperty("page", "auto", "important");
	}
	delete window[key];
	return true;
})()`

// addPageAreaScript adds a link that covers the area between the margins of
// each page.
const addPageAreaScript = `(() => {
	const link = document.createElement("a");
	link.id = "gotenberg-page-area";
	link.href = "` + pageAreaURI + `";
	link.style.cssText = "all: initial !important; position: fixed !important; inset: 0 !important; display: block !important";
	document.documentElement.append(link);
	return true;
})()`

// removePageAreaScript removes the link of [addPageAreaScript].
const removePageAreaScript = `(() => {
	document.getElementById("gotenberg-page-area")?.remove();
	return true;
})()`

// setPageScript sets the size and the margins of the page over the ones of the
// stylesheets. Among important declarations, Chromium takes the first @page
// rule. The policy of the page may refuse a style element, but not the other
// way, where the rule comes last.
const setPageScript = `(() => {
	const declarations = "%s";
	const rules = "@page { " + declarations + " } @page :first { " + declarations + " }";

	document.getElementById("gotenberg-page")?.remove();
	const style = document.createElement("style");
	style.id = "gotenberg-page";
	style.textContent = rules;
	(document.head || document.documentElement).prepend(style);

	const sheet = new CSSStyleSheet();
	sheet.replaceSync(rules);
	document.adoptedStyleSheets = [sheet, ...document.adoptedStyleSheets];
	return true;
})()`

// settleScript waits for the fonts and for two frames, the time scripts take
// to draw again in a new viewport, and for a second at most.
const settleScript = `(async () => {
	const frame = () => new Promise((resolve) => requestAnimationFrame(resolve));
	const settled = (async () => {
		await frame();
		await document.fonts.ready;
		await frame();
	})();
	await Promise.race([settled, new Promise((resolve) => setTimeout(resolve, 1000))]);
	return true;
})()`

// noteHeightsScript notes the place and the height of each element, but for
// the fixed ones, which no page grows for, and what they hold.
const noteHeightsScript = `(() => {
	const elements = [];
	const fixed = new Set();
	for (const element of Document.prototype.querySelectorAll.call(document, "*")) {
		if (fixed.has(element.parentElement) || getComputedStyle(element).position === "fixed") {
			fixed.add(element);
			continue;
		}
		elements.push(element);
	}
	const boxes = new Float64Array(2 * elements.length);
	elements.forEach((element, i) => {
		const box = element.getBoundingClientRect();
		boxes[2 * i] = box.top;
		boxes[2 * i + 1] = box.height;
	});
	window[Symbol.for("gotenberg-heights")] = { elements, boxes };
	return true;
})()`

// heightProperties lists the properties that may depend on the height of the
// viewport, and change the one of the document.
const heightProperties = `["height", "min-height", "max-height", "width", "padding-top", "padding-bottom", "margin-top", "margin-bottom", "font-size", "line-height", "row-gap", "flex-basis", "grid-template-rows"]`

// noteTallHeightsScript notes the styles of the elements that moved, or whose
// height changed, since [noteHeightsScript].
const noteTallHeightsScript = `(() => {
	const { elements, boxes } = window[Symbol.for("gotenberg-heights")];
	const changed = [];
	elements.forEach((element, i) => {
		const box = element.getBoundingClientRect();
		if (box.top !== boxes[2 * i] || box.height !== boxes[2 * i + 1]) {
			const style = getComputedStyle(element);
			changed.push([element, ` + heightProperties + `.map((property) => style.getPropertyValue(property))]);
		}
	});
	window[Symbol.for("gotenberg-heights")] = changed;
	return true;
})()`

// keepHeightsScript sets on each element of [noteTallHeightsScript] the styles
// it has now, where they differ.
const keepHeightsScript = `(() => {
	const properties = ` + heightProperties + `;
	const kept = window[Symbol.for("gotenberg-heights")].map(([element, tall]) => {
		const style = getComputedStyle(element);
		const present = properties.map((property) => style.getPropertyValue(property));
		const styles = properties.map((property, i) => [property, present[i]]).filter((_, i) => present[i] !== tall[i]);
		// Under the viewport, as with a top of 100vh, and not at its bottom.
		if (style.position === "absolute" && parseFloat(style.bottom) < 0) {
			styles.push(["top", style.top]);
		}
		return [element, styles];
	});
	for (const [element, styles] of kept) {
		for (const [property, value] of styles) {
			element.style?.setProperty(property, value, "important");
		}
	}
	delete window[Symbol.for("gotenberg-heights")];
	return true;
})()`
